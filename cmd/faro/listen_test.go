package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// shortSocketDir is a private directory short enough for a Unix socket path under any TMPDIR the gate uses.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "faro-l-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// The UID stub sits below the live Unix listener's authorization decision. Neither a bearer nor a client-supplied
// peer header turns a foreign or unidentified peer into the owner, and the handler behind it never runs; the
// daemon's own user does reach it, under the owner actor.
func TestUnixSocketRefusesAForeignPeer(t *testing.T) {
	socket, err := listenUnix(filepath.Join(shortSocketDir(t), "api", "faro.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var peer atomic.Value // "foreign", "unidentified" or "owner"
	peer.Store("foreign")
	original := unixPeerUID
	t.Cleanup(func() { unixPeerUID = original })
	unixPeerUID = func(c *net.UnixConn) (uint32, error) {
		uid, err := original(c)
		switch peer.Load() {
		case "foreign":
			uid ^= 1
		case "unidentified":
			return 0, os.ErrPermission
		}
		return uid, err
	}
	var served atomic.Int32
	server := unixServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		if got := r.Header.Get(peerHeader); got != strconv.Itoa(os.Geteuid()) {
			t.Errorf("the owner's request reached the handler with peer header %q", got)
		}
		w.WriteHeader(http.StatusNoContent)
	}), defaultOwnerActor)
	go func() { _ = server.Serve(socket.UnixListener) }()
	t.Cleanup(func() {
		_ = server.Close()
		socket.remove()
	})
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket.path)
		},
		DisableKeepAlives: true,
	}, Timeout: liveWait(t)}

	send := func(method string) (int, contract.ErrorCode) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, localBase+"/v1/tasks", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer a-configured-client-token")
		req.Header.Set(peerHeader, strconv.Itoa(os.Geteuid()))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body struct{ Code contract.ErrorCode }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Code
	}
	for _, who := range []string{"foreign", "unidentified"} {
		peer.Store(who)
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if status, code := send(method); status != http.StatusForbidden || code != contract.ErrorCodeForbidden {
				t.Errorf("%s peer %s: HTTP %d %q, want 403 forbidden", who, method, status, code)
			}
		}
	}
	if n := served.Load(); n != 0 {
		t.Fatalf("a refused peer reached the handler %d times", n)
	}
	peer.Store("owner")
	if status, _ := send(http.MethodPost); status != http.StatusNoContent || served.Load() != 1 {
		t.Errorf("the daemon's own user got HTTP %d and reached the handler %d times, want 204 once", status, served.Load())
	}
}

// K-61. The configured localhost reaches the TCP bind as the numeric loopback address, never as a name the
// resolver could send elsewhere.
func TestServeNormalizesLocalhostBeforeTCPBind(t *testing.T) {
	var asked []string
	original := listenTCP
	t.Cleanup(func() { listenTCP = original })
	listenTCP = func(network, address string) (net.Listener, error) {
		asked = append(asked, network+" "+address)
		return original(network, "127.0.0.1:0")
	}
	cfg := contract.Config{Server: contract.ConfigServer{
		UnixSocket: contract.AbsPath(filepath.Join(shortSocketDir(t), "api", "faro.sock")),
		HTTPListen: &contract.ConfigServerHTTPListen{Host: "localhost", Port: 8123},
	}}
	servers, err := listeners(cfg, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	closeAll(servers)
	if !slices.Equal(asked, []string{"tcp 127.0.0.1:8123"}) {
		t.Errorf("TCP binds = %q, want the numeric loopback address alone", asked)
	}
}
