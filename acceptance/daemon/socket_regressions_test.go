package daemon_test

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// K-59. Startup may replace a stale socket only inside a private,
// owner-controlled directory.
func TestServeRequiresPrivateSocketDirectory(t *testing.T) {
	f := newFixture(t)
	parent := filepath.Dir(f.socket)
	stale := staleSocket(t, f.socket)
	must(t, os.Chmod(parent, 0777))

	p := start(t, faroBinary, f)
	if awaitStartOutcome(t, p, f.socket) {
		p.terminate(t)
		t.Fatal("daemon replaced a stale socket in a directory writable by other users")
	}
	got := strings.ToLower(p.refuse(t, exitDeadline))
	if !containsAny(got, parent, "socket", "directory") {
		t.Errorf("refusal should identify the unsafe socket directory, got:\n%s", got)
	}
	sameSocket(t, f.socket, stale)
}

// K-59. Keep the first daemon alive while a stale inode occupies its socket
// pathname. A second data directory and lock file must grant no right to replace it.
func TestServeSerializesSharedSocketReplacement(t *testing.T) {
	first, second := newFixture(t), newFixture(t)
	second.socket = first.socket
	second.cfg["server"].(document)["unix_socket"] = first.socket
	second.writeConfig(t)

	p := start(t, faroBinary, first)
	p.awaitUnix(t, first.socket)
	must(t, os.Rename(first.socket, first.socket+".old"))
	stale := staleSocket(t, first.socket)

	q := start(t, faroBinary, second)
	if awaitStartOutcome(t, q, first.socket) {
		q.terminate(t)
		t.Fatal("second daemon replaced a stale inode at the first daemon's locked socket pathname")
	}
	got := strings.ToLower(q.refuse(t, exitDeadline))
	if !containsAny(got, "socket", "lock", "address", "bind") {
		t.Errorf("refusal should identify socket contention, got:\n%s", got)
	}
	sameSocket(t, first.socket, stale)
	p.terminate(t)
}

// K-59. Closing Faro's bound listener must leave a replacement pathname alone,
// even when the replacement is another live Unix listener owned by the caller.
func TestServeShutdownPreservesReplacementSocket(t *testing.T) {
	f := newFixture(t)
	staleSocket(t, f.socket)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	must(t, os.Rename(f.socket, f.socket+".old"))
	replacement := listenUnix(t, f.socket)
	t.Cleanup(func() { _ = replacement.Close() })
	info, err := os.Lstat(f.socket)
	must(t, err)

	p.terminate(t)
	sameSocket(t, f.socket, info)
	conn := dialUnix(t, f.socket)
	must(t, conn.Close())
}

// K-60. Authorization precedence depends on header presence. Empty and
// repeated values must never submit as the owner or as a bearer client.
func TestServeRejectsEmptyAndRepeatedAuthorization(t *testing.T) {
	f := newFixture(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	client := unixClient(t, f.socket)
	resp, err := request(t, t.Context(), client, http.MethodPost, "http://faro/v1/switches", "", pauseBody(t))
	response(t, resp, err, http.StatusOK)
	spec := jsonBytes(t, example[document](t, "task-spec.research"))
	bearer := "Bearer " + writeCredential
	for _, row := range []struct {
		name   string
		values []string
	}{
		{"empty", []string{""}},
		{"empty_then_bearer", []string{"", bearer}},
		{"bearer_then_empty", []string{bearer, ""}},
		{"repeated_bearer", []string{bearer, bearer}},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(row.name+"/"+method, func(t *testing.T) {
				req, err := http.NewRequestWithContext(t.Context(), method, unixTasks, bytes.NewReader(spec))
				must(t, err)
				req.Header.Set("Content-Type", "application/json")
				for _, value := range row.values {
					req.Header.Add("Authorization", value)
				}
				resp, err := client.Do(req)
				out := response(t, resp, err, http.StatusUnauthorized)
				refusal := decodeAs[*contract.Error](t, errorSchema, out)
				if refusal.Code != contract.ErrorCodeUnauthenticated {
					t.Errorf("authorization refusal code = %q, want unauthenticated", refusal.Code)
				}
			})
		}
	}
	db := f.openDB(t, "ro")
	var submitted int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM events WHERE kind='task.submitted'").Scan(&submitted))
	if submitted != 0 {
		t.Errorf("empty or repeated Authorization appended %d task.submitted events", submitted)
	}
	p.terminate(t)
}

// K-61. A wildcard is a non-loopback listener even when clients on the
// test host can reach it via 127.0.0.1.
func TestServeRefusesPlaintextWildcardTCP(t *testing.T) {
	f := newFixture(t)
	configureTCP(t, f)
	f.cfg["server"].(document)["http_listen"].(document)["host"] = "0.0.0.0"
	f.writeConfig(t)
	stale := staleSocket(t, f.socket)

	p := start(t, faroBinary, f)
	if awaitStartOutcome(t, p, f.socket) {
		p.awaitUnix(t, f.socket)
		p.terminate(t)
		t.Fatal("daemon accepted a wildcard plaintext TCP bind")
	}
	got := strings.ToLower(p.refuse(t, exitDeadline))
	if !containsAny(got, "loopback", "tls", "plaintext") {
		t.Errorf("refusal should explain the plaintext bind restriction, got:\n%s", got)
	}
	sameSocket(t, f.socket, stale)
}
