package step10_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
)

const modelHost = "model.example.invalid"
const oauthHost = "oauth.example.invalid"

// AC-7. Only exact HTTPS authorities reach the dialer over the trusted Unix socket.
func TestModelProxyAllowlist(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		dials := make(chan string, 32)
		addr := startModelProxy(t, dials)
		for _, test := range []struct {
			name, request string
			allowed       bool
		}{
			{"model", "CONNECT " + modelHost + ":443", true},
			{"oauth", "CONNECT " + oauthHost + ":443", true},
			{"research web", "CONNECT web.example.invalid:443", false},
			{"suffix", "CONNECT " + modelHost + ".evil.invalid:443", false},
			{"subdomain", "CONNECT extra." + modelHost + ":443", false},
			{"numeric address", "CONNECT 127.0.0.1:443", false},
			{"wrong port", "CONNECT " + modelHost + ":80", false},
			{"userinfo", "CONNECT " + modelHost + "@elsewhere.invalid:443", false},
			{"path in CONNECT", "CONNECT " + modelHost + ":443/path", false},
			{"forward request", "GET https://" + modelHost + "/redirect", false},
		} {
			t.Run(test.name, func(t *testing.T) {
				probeProxy(t, addr, test.request, test.allowed, false, dials)
			})
		}
	})
}

func startModelProxy(t *testing.T, dials chan<- string) string {
	t.Helper()
	bound := livewait.Bound(t)
	handler := modelProxy([]string{modelHost, oauthHost}, func(_ context.Context, _, address string) (net.Conn, error) {
		dials <- address
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			_ = server.SetDeadline(time.Now().Add(bound))
			var b [4]byte
			if _, err := io.ReadFull(server, b[:]); err == nil && string(b[:]) == "ping" {
				_, _ = server.Write([]byte("pong"))
			}
		}()
		return client, nil
	})
	return serveUnixProxy(t, handler)
}

func serveUnixProxy(t *testing.T, handler http.Handler) string {
	t.Helper()
	addr := filepath.Join(shortDir(t), "proxy.sock")
	ln, err := net.Listen("unix", addr)
	must(t, err)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: livewait.Bound(t)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	t.Cleanup(func() {
		must(t, server.Close())
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Unix proxy listener: %v", err)
		}
	})
	return addr
}

// Round 2 AC-7. The tunnel forwards bytes already read by the HTTP server
// and releases both sides when the upstream tunnel is finished.
func TestModelProxyTunnelLifecycle(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		t.Run("buffered-client-bytes", func(t *testing.T) {
			dials := make(chan string, 1)
			addr := startModelProxy(t, dials)
			probeProxy(t, addr, "CONNECT "+modelHost+":443", true, true, dials)
		})
		t.Run("upstream-eof", func(t *testing.T) {
			handler := modelProxy([]string{modelHost}, func(context.Context, string, string) (net.Conn, error) {
				proxy, upstream := net.Pipe()
				go func() {
					_, _ = io.WriteString(upstream, "pong")
					_ = upstream.Close()
				}()
				return proxy, nil
			})
			conn, err := net.DialTimeout("unix", serveUnixProxy(t, handler), livewait.Bound(t))
			must(t, err)
			t.Cleanup(func() { must(t, conn.Close()) })
			must(t, conn.SetDeadline(time.Now().Add(livewait.Bound(t))))
			_, err = io.WriteString(conn, "CONNECT "+modelHost+":443 HTTP/1.1\r\nHost: "+modelHost+":443\r\n\r\n")
			must(t, err)
			reader := bufio.NewReader(conn)
			response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
			must(t, err)
			if response.StatusCode != http.StatusOK {
				t.Fatalf("CONNECT returned %d", response.StatusCode)
			}
			var pong [4]byte
			_, err = io.ReadFull(reader, pong[:])
			must(t, err)
			if string(pong[:]) != "pong" {
				t.Fatalf("expected pong, got %q", pong[:])
			}
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				t.Errorf("upstream EOF failed to close the client tunnel: %v", err)
			}
		})
	})
}

func probeProxy(t *testing.T, socket, request string, allowed, sendEarly bool, dials <-chan string) {
	t.Helper()
	conn, err := net.DialTimeout("unix", socket, livewait.Bound(t))
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	must(t, conn.SetDeadline(time.Now().Add(livewait.Bound(t))))
	header := request + " HTTP/1.1\r\nHost: " + modelHost + ":443\r\n\r\n"
	if sendEarly {
		header += "ping"
	}
	_, err = io.WriteString(conn, header)
	must(t, err)
	reader := bufio.NewReader(conn)
	reply, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	must(t, err)
	if allowed {
		if reply.StatusCode != http.StatusOK {
			t.Fatalf("approved tunnel %q returned %d", request, reply.StatusCode)
		}
		select {
		case got := <-dials:
			if got != request[len("CONNECT "):] {
				t.Fatalf("proxy dialed %q for %q", got, request)
			}
		default:
			t.Fatal("proxy returned success without opening a tunnel")
		}
		if !sendEarly {
			_, err = io.WriteString(conn, "ping")
			must(t, err)
		}
		var response [4]byte
		_, err = io.ReadFull(reader, response[:])
		if err != nil {
			t.Fatalf("tunnel failed to forward ping and deliver pong: %v", err)
		}
		if string(response[:]) != "pong" {
			t.Fatalf("approved tunnel returned %q", response)
		}
		return
	}
	defer func() { _ = reply.Body.Close() }()
	if reply.StatusCode < 400 || reply.StatusCode >= 500 {
		t.Errorf("unapproved request %q returned %d, want a client refusal", request, reply.StatusCode)
	}
	select {
	case got := <-dials:
		t.Errorf("unapproved request %q reached upstream %q", request, got)
	default:
	}
}

// X-49. The run's own payload serves its model proxy on `<run dir>/model.sock`:
// with no daemon anywhere, a turn inside the container tunnels to the model
// host through that socket and to nothing else, the container mounts exactly
// that socket, and the socket goes when the run's container is closed. The
// socket's path is longer than a Unix socket address can hold, as a run dir
// under a long data or temporary directory makes it: binding and serving it
// must not depend on that length.
func TestRunModelProxyServesTheTurnWithoutDaemon(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		requireRunProxySettings(t)
		f := preparedRun(t)
		deep := filepath.Join(string(f.job.Paths.RunDir), strings.Repeat("d", 100))
		must(t, os.Mkdir(deep, 0700))
		socket := filepath.Join(deep, "model.sock")
		if len(socket) <= 108 {
			t.Fatalf("socket path %q fits a Unix socket address; the test needs one that does not", socket)
		}
		dials := make(chan string, 8)
		f.settings.proxySocket, f.settings.proxyAllowed = socket, []string{modelHost, oauthHost}
		f.settings.proxyDial = func(_ context.Context, _, address string) (net.Conn, error) {
			dials <- address
			client, upstream := net.Pipe()
			_ = upstream.Close()
			return client, nil
		}
		f.fake.put(t, "proxy-probe", socket)
		f.fake.put(t, "proxy-probe-targets", modelHost+":443\nweb.example.invalid:443\n")
		run := containerRuntime(f)
		_, err := run.Run(withTimeout(t), invocationFor(f.job))
		must(t, err)

		got := string(read(t, filepath.Join(f.fake.root, "proxy-probe-results")))
		if want := modelHost + ":443 200\nweb.example.invalid:443 403\n"; got != want {
			t.Errorf("CONNECT answers through the run's socket during the turn:\n%s\nwant:\n%s", got, want)
		}
		close(dials)
		var dialed []string
		for address := range dials {
			dialed = append(dialed, address)
		}
		if len(dialed) != 1 || dialed[0] != modelHost+":443" {
			t.Errorf("proxy dialed %q, want only the model host", dialed)
		}
		var create []string
		for _, call := range f.fake.calls(t) {
			if call[0] == "create" {
				create = call
			}
		}
		checkMounts(t, f, create)
		if env := values(create, "--env"); !slices.Contains(env, "FARO_MODEL_PROXY_SOCKET="+socket) {
			t.Errorf("container environment %q does not name the run's socket", env)
		}

		ctx, cancel := livewait.Detached(t)
		defer cancel()
		must(t, run.Close(ctx, f.job))
		if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the run's model proxy socket outlived its container: %v", err)
		}
	})
}
