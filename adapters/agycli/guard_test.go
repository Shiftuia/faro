package agycli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAccountHomeThatHoldsTheFaroUsersHomeIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(root, "user")
	account := filepath.Join(own, ".agy-accounts", "dima")
	if err := os.MkdirAll(account, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", own)
	r := New()
	for _, path := range []string{own, root} {
		if _, err := r.Secrets(path); err == nil {
			t.Errorf("Secrets(%s) accepted a home that holds the faro user's own", path)
		}
	}
	if _, err := r.Secrets(account); err != nil {
		t.Errorf("Secrets(dedicated home) = %v", err)
	}
}

func TestStatusCodeIsAWholeNumber(t *testing.T) {
	for text, want := range map[string]bool{
		"request failed: 429 too many": true, "429": true, "http/1.1 401.": true,
		"id 14291 failed": false, "sent 4290 bytes": false, "port 1429": false,
	} {
		if got := containsCode(text, []string{"429", "401"}); got != want {
			t.Errorf("containsCode(%q) = %v, want %v", text, got, want)
		}
	}
}
