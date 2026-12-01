package step10_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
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
	handler := modelProxy([]string{modelHost, oauthHost}, func(_ context.Context, _, address string) (net.Conn, error) {
		dials <- address
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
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
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second}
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
			conn, err := net.DialTimeout("unix", serveUnixProxy(t, handler), 2*time.Second)
			must(t, err)
			t.Cleanup(func() { must(t, conn.Close()) })
			must(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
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
	conn, err := net.DialTimeout("unix", socket, 3*time.Second)
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	must(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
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
