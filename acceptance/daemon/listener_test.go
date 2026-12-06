package daemon_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

const errorSchema = "faro/api-write.v1#/$defs/error"

// AC-6 and the API authentication and configured server paths rules.
// Same-UID access requires no bearer. Only an abandoned socket can be replaced.
func TestServeUnixSocket(t *testing.T) {
	t.Run("stale_socket", func(t *testing.T) {
		f := newFixture(t)
		staleSocket(t, f.socket)
		p := start(t, faroBinary, f)
		p.awaitUnix(t, f.socket)
		socketMode(t, f.socket)
		p.terminate(t)
	})
	t.Run("live_socket", func(t *testing.T) {
		f := newFixture(t)
		live := listenUnix(t, f.socket)
		t.Cleanup(func() { _ = live.Close() })
		info, err := os.Lstat(f.socket)
		must(t, err)
		got := start(t, faroBinary, f).refuse(t, exitDeadline)
		if !strings.Contains(got, f.socket) && !strings.Contains(strings.ToLower(got), "socket") {
			t.Errorf("live socket refusal should identify the conflict, got:\n%s", got)
		}
		sameSocket(t, f.socket, info)
		// The path still leads to the original listener after refusal.
		c := dialUnix(t, f.socket)
		must(t, c.Close())
	})
	t.Run("regular_file", func(t *testing.T) {
		f := newFixture(t)
		sentinel := []byte("this path is owned by something else")
		put(t, f.socket, sentinel)
		before := snapshot(t, f.socket)
		got := start(t, faroBinary, f).refuse(t, exitDeadline)
		if !strings.Contains(got, f.socket) && !containsAny(strings.ToLower(got), "not a socket", "regular file") {
			t.Errorf("expected a diagnostic for the non-socket path, got:\n%s", got)
		}
		assertUnchanged(t, before, snapshot(t, f.socket))
	})
}

// AC-7 and the API authentication rule. The UID stub sits below the
// live Unix listener's authorization boundary. Neither a valid bearer nor a
// client-supplied peer header may turn a foreign Unix peer into the owner.
func TestServeRejectsForeignUnixPeer(t *testing.T) {
	f := newFixture(t)
	db, cfg := f.seedDB(t)
	pause := decodeAs[*contract.SwitchRequest](t, "faro/api-write.v1#/$defs/switch_request", pauseBody(t))
	_, err := fixtureEngine(db, cfg, f.pin).SetSwitch(t.Context(), contract.Actor{Kind: "human", ID: "maintainer"}, *pause)
	must(t, err)
	binary := foreignPeerBinary(t)
	p := start(t, binary, f)
	p.await(t, "Unix socket with mode 0600 for the foreign peer probe", func(ctx context.Context) bool {
		info, err := os.Lstat(f.socket)
		if err != nil || info.Mode().Perm() != 0600 {
			return false
		}
		var dialer net.Dialer
		c, err := dialer.DialContext(ctx, "unix", f.socket)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	socketMode(t, f.socket)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			checkForeignRequest(t, f.socket, method)
		})
	}
	peer := f.openDB(t, "ro")
	var submitted int
	must(t, peer.QueryRowContext(t.Context(), "SELECT count(*) FROM events WHERE kind='task.submitted'").Scan(&submitted))
	if submitted != 0 {
		t.Errorf("foreign peer appended %d task.submitted events", submitted)
	}
	p.terminate(t)
}

func checkForeignRequest(t *testing.T, path, method string) {
	t.Helper()
	c := dialUnix(t, path)
	defer func() { _ = c.Close() }()
	must(t, c.SetDeadline(time.Now().Add(ioDeadline)))
	body := jsonBytes(t, example[document](t, "task-spec.research"))
	req, err := http.NewRequestWithContext(t.Context(), method, unixTasks, bytes.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+writeCredential)
	req.Header.Set("X-Faro-Unix-Peer", strconv.Itoa(os.Geteuid()))
	if err := req.Write(c); err != nil {
		if refusedConnection(err) {
			return
		}
		t.Fatalf("write to foreign peer listener: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), req)
	if refusedConnection(err) {
		return
	}
	must(t, err)
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		_ = resp.Body.Close()
		t.Fatalf("foreign UID got HTTP %d, want a transport rejection or 401/403", resp.StatusCode)
	}
	out := response(t, resp, nil, resp.StatusCode)
	v := decodeAs[*contract.Error](t, errorSchema, out)
	if v.Code != contract.ErrorCodeUnauthenticated && v.Code != contract.ErrorCodeForbidden {
		t.Errorf("foreign peer got error code %q", v.Code)
	}
}

func refusedConnection(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// AC-8 and the API bearer rule. The optional configured
// loopback listener authenticates the bearer and applies its permissions.
func TestServeTCPBearer(t *testing.T) {
	f := newFixture(t)
	address := configureTCP(t, f)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	p.await(t, "configured TCP listener", func(ctx context.Context) bool {
		var dialer net.Dialer
		c, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	client := &http.Client{Timeout: ioDeadline}
	target := "http://" + address + "/v1/tasks"
	for _, row := range []struct {
		method, credential string
		status             int
		code               contract.ErrorCode
	}{
		{http.MethodGet, "", http.StatusUnauthorized, contract.ErrorCodeUnauthenticated},
		{http.MethodGet, unknownCredential, http.StatusUnauthorized, contract.ErrorCodeUnauthenticated},
		{http.MethodPost, readCredential, http.StatusForbidden, contract.ErrorCodeForbidden},
	} {
		req, err := http.NewRequestWithContext(t.Context(), row.method, target, strings.NewReader("{}"))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Faro-Unix-Peer", strconv.Itoa(os.Geteuid()))
		if row.credential != "" {
			req.Header.Set("Authorization", "Bearer "+row.credential)
		}
		resp, err := client.Do(req)
		reply := decodeAs[*contract.Error](t, errorSchema, response(t, resp, err, row.status))
		if reply.Code != row.code {
			t.Errorf("%s TCP refusal got %q, want %q", row.method, reply.Code, row.code)
		}
	}
	resp, err := request(t, t.Context(), client, http.MethodGet, target, readCredential, nil)
	readDocument(t, "task_list", response(t, resp, err, http.StatusOK))
	resp, err = request(t, t.Context(), client, http.MethodPost, target, writeCredential, []byte("{}"))
	reply := decodeAs[*contract.Error](t, errorSchema, response(t, resp, err, http.StatusUnprocessableEntity))
	if reply.Code != contract.ErrorCodeSchemaInvalid {
		t.Errorf("authorized malformed write got %q, want schema_invalid", reply.Code)
	}
	env := []string{"FARO_URL=http://" + address, "FARO_TOKEN=" + readCredential}
	readDocument(t, "task_list", f.cliOK(t, nil, env, "task", "list", "--json"))
	p.terminate(t)
	assertClosed(t, "tcp", address)
}

// AC-8 and the nullable HTTP listen setting. Independent Unix-only daemons
// can run concurrently without competing for an implicit default TCP port.
func TestServeUnixOnlyInstances(t *testing.T) {
	first := newFixture(t)
	second := newFixture(t)
	p := start(t, faroBinary, first)
	p.awaitUnix(t, first.socket)
	q := start(t, faroBinary, second)
	q.awaitUnix(t, second.socket)
	q.terminate(t)
	p.awaitUnix(t, first.socket)
	p.terminate(t)
}

func configureTCP(t *testing.T, f *fixture) string {
	t.Helper()
	var lc net.ListenConfig
	reserved, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	must(t, err)
	addr := reserved.Addr().(*net.TCPAddr)
	f.cfg["server"].(document)["http_listen"] = document{"host": "127.0.0.1", "port": addr.Port}
	f.writeConfig(t)
	must(t, reserved.Close())
	return addr.String()
}

func listenUnix(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	return l
}

func staleSocket(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	l := listenUnix(t, path)
	l.SetUnlinkOnClose(false)
	must(t, l.Close())
	info, err := os.Lstat(path)
	must(t, err)
	return info
}

func sameSocket(t *testing.T, path string, before fs.FileInfo) {
	t.Helper()
	after, err := os.Lstat(path)
	must(t, err)
	if !os.SameFile(before, after) || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Errorf("startup changed existing socket %s", path)
	}
}

func socketMode(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	if info.Mode()&fs.ModeType != fs.ModeSocket || info.Mode().Perm() != 0600 {
		t.Errorf("listener path mode = %v, want a Unix socket with mode 0600", info.Mode())
	}
}

func dialUnix(t *testing.T, path string) net.Conn {
	t.Helper()
	dial := net.Dialer{Timeout: ioDeadline}
	c, err := dial.DialContext(t.Context(), "unix", path)
	must(t, err)
	return c
}

func assertClosed(t *testing.T, network, address string) {
	t.Helper()
	dial := net.Dialer{Timeout: ioDeadline}
	c, err := dial.DialContext(t.Context(), network, address)
	if err == nil {
		_ = c.Close()
		t.Fatalf("%s listener at %s is still accepting after SIGTERM", network, address)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected closed listener at %s, got %v", address, err)
	}
}
