package daemon_test

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
)

const submitOnlyCredential = "daemon-fixture-submit-only"

// TestServeUIAuth pins AC-1 and AC-2 on the composed daemon: faro serve
// mounts the read-only pages on its loopback listener behind the read
// permission, and every answer, refusals and the stylesheet included,
// forbids script and foreign framing.
func TestServeUIAuth(t *testing.T) {
	f := newFixture(t)
	f.cfg["clients"] = append(f.cfg["clients"].([]document), client("writer", submitOnlyCredential, "submit"))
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
	for _, row := range []struct {
		path, credential, contentType string
		status                        int
	}{
		{"/ui/", readCredential, "text/html", http.StatusOK},
		{"/ui/", "", "text/html", http.StatusUnauthorized},
		{"/ui/", unknownCredential, "text/html", http.StatusUnauthorized},
		{"/ui/", submitOnlyCredential, "text/html", http.StatusForbidden},
		{"/ui/tasks/0193a1b2-0000-7000-8000-000000000999", readCredential, "text/html", http.StatusNotFound},
		{"/ui/static/faro.css", readCredential, "text/css", http.StatusOK},
	} {
		resp, err := request(t, t.Context(), client, http.MethodGet, "http://"+address+row.path, row.credential, nil)
		body := strings.ToLower(string(response(t, resp, err, row.status)))
		if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, row.contentType) {
			t.Errorf("GET %s: content type %q, want %s", row.path, got, row.contentType)
		}
		policy := resp.Header.Get("Content-Security-Policy")
		for _, directive := range []string{"script-src 'none'", "frame-ancestors 'self'"} {
			if !strings.Contains(policy, directive) {
				t.Errorf("GET %s: Content-Security-Policy %q lacks %q", row.path, policy, directive)
			}
		}
		if strings.Contains(body, "<script") || strings.Contains(body, "<form") {
			t.Errorf("GET %s: the page carries a script or a form", row.path)
		}
	}
	resp, err := request(t, t.Context(), client, http.MethodPost, "http://"+address+"/ui/", readCredential, nil)
	must(t, err)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /ui/: status %d, want 405", resp.StatusCode)
	}
	p.terminate(t)
}
