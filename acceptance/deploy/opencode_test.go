package deploy_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// withOpencodeAccount adds an enabled opencode account whose token_file is home, with a default limit reset window,
// and a routing row that tries a data_use=none opencode candidate before a paid subscription fallback.
func withOpencodeAccount(f *fixture, home string) {
	routing := table(f.cfg, "routing")
	accounts, _ := routing["accounts"].([]map[string]any)
	routing["accounts"] = append(accounts, map[string]any{
		"id": "opencode-free", "cli": "opencode", "token_file": home, "enabled": true, "limit_reset_after_min": 1440,
	})
	routing["table"] = []map[string]any{
		{"work_type": "*", "stage": "*", "tier": "*",
			"candidates": []map[string]any{{"cli": "subscription", "model": "sonnet", "effort": "medium"}}},
		{"work_type": "research", "stage": "*", "tier": "*",
			"candidates": []map[string]any{
				{"cli": "opencode", "model": "opencode/free-model", "effort": "high", "data_use": "none"},
				{"cli": "subscription", "model": "sonnet", "effort": "medium"},
			}},
	}
}

// AC-1, AC-2: an opencode account's home directory, limit_reset_after_min and a routing row carrying a data_use
// candidate before a paid fallback validate cleanly.
func TestValidateAdmitsAnOpencodeAccountByItsHome(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.root, "opencode-home")
	must(t, os.MkdirAll(filepath.Join(home, ".local", "share", "opencode"), 0o700))
	withOpencodeAccount(f, home)
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// AC-1: an opencode account whose home is missing or is a regular file is refused before serve opens anything,
// naming the account's token_file.
func TestValidateRefusesAnOpencodeAccountWithoutItsHome(t *testing.T) {
	for _, c := range []struct {
		name string
		home func(f *fixture) string
	}{
		{"missing", func(f *fixture) string { return filepath.Join(f.root, "absent-opencode-home") }},
		{"a file", func(f *fixture) string { return filepath.Join(f.root, "secrets.env") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			withOpencodeAccount(f, c.home(f))
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			message, ended := strings.CutSuffix(stderr, "\n")
			if code != 1 || stdout != "" || !ended || message == "" {
				t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 1 and one refusal on stderr", code, stdout, stderr)
			}
			if !strings.Contains(message, "routing.accounts[1].token_file") {
				t.Errorf("refusal %q does not name routing.accounts[1].token_file", message)
			}
			if got := f.stateEntries(t); len(got) != 0 {
				t.Errorf("validate left %q in the state dir", got)
			}
		})
	}
}

// AC-2: a routing row whose every candidate declares data_use has no paid fallback for a repo without a ceiling,
// so config load refuses it before serve starts.
func TestValidateRefusesRoutingRowWithOnlyDataUseCandidates(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.root, "opencode-home")
	must(t, os.MkdirAll(home, 0o700))
	withOpencodeAccount(f, home)
	routing := table(f.cfg, "routing")
	routing["table"] = []map[string]any{
		{"work_type": "*", "stage": "*", "tier": "*",
			"candidates": []map[string]any{{"cli": "subscription", "model": "sonnet", "effort": "medium"}}},
		{"work_type": "research", "stage": "*", "tier": "*",
			"candidates": []map[string]any{
				{"cli": "opencode", "model": "opencode/free-a", "effort": "high", "data_use": "none"},
				{"cli": "opencode", "model": "opencode/free-b", "effort": "high", "data_use": "retains"},
			}},
	}
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	message, ended := strings.CutSuffix(stderr, "\n")
	if code != 1 || stdout != "" || !ended || message == "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 1 and one refusal on stderr", code, stdout, stderr)
	}
	if !strings.Contains(message, "data_use") {
		t.Errorf("refusal %q does not name data_use", message)
	}
}

// AC-2: no shipped work type and no documented default routing row routes to opencode: the owner opts repos and rows
// in through configuration.
func TestNoShippedWorkTypeRoutesToOpencode(t *testing.T) {
	entries, err := os.ReadDir(shipped.WorkTypesDir(t))
	must(t, err)
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var declaration any
		must(t, json.Unmarshal(shipped.Read(t, filepath.Join("config", "work-types", entry.Name())), &declaration))
		if path, found := namesCLI(declaration, "opencode", entry.Name()); found {
			t.Errorf("shipped work type routes to opencode at %s", path)
		}
	}
	f := newFixture(t)
	cfg := f.load(t, f.cfg)
	for i, row := range cfg.Routing.Table {
		for _, c := range row.Candidates {
			if c.CLI == contract.CLIOpencode {
				t.Errorf("default routing.table[%d] (%s, %s, %s) routes to opencode", i, row.WorkType, row.Stage, row.Tier)
			}
		}
	}
}
