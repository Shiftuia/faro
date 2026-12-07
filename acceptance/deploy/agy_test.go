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

// withAgyAccount adds an enabled agy account whose token_file is home, and the routing rows that
// make it routable: the fallback stays on the subscription, and the owner's own row sends
// research to an agy Gemini model.
func withAgyAccount(f *fixture, home string) {
	routing := table(f.cfg, "routing")
	accounts, _ := routing["accounts"].([]map[string]any)
	routing["accounts"] = append(accounts, map[string]any{
		"id": "agy-owner", "cli": "agy", "token_file": home, "enabled": true,
	})
	routing["table"] = []map[string]any{
		{"work_type": "*", "stage": "*", "tier": "*",
			"candidates": []map[string]any{{"cli": "subscription", "model": "sonnet", "effort": "medium"}}},
		{"work_type": "research", "stage": "*", "tier": "*",
			"candidates": []map[string]any{{"cli": "agy", "model": "gemini-3.1-pro-high", "effort": "high"}}},
	}
}

// agy is routable: a config naming an agy account by its home directory and routing a work type
// to it validates, as serve would start on it.
func TestValidateAdmitsAnAgyAccountByItsHome(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.root, "agy-home")
	must(t, os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli"), 0o700))
	withAgyAccount(f, home)
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// An agy account whose home is missing, or is a file, is refused before serve opens anything,
// naming the account's token_file.
func TestValidateRefusesAnAgyAccountWithoutItsHome(t *testing.T) {
	for _, c := range []struct {
		name string
		home func(f *fixture) string
	}{
		{"missing", func(f *fixture) string { return filepath.Join(f.root, "absent-agy-home") }},
		{"a file", func(f *fixture) string { return filepath.Join(f.root, "secrets.env") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			withAgyAccount(f, c.home(f))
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

// No shipped work type, and no route the documented defaults supply, sends a stage to agy: the
// owner turns it on per work type in the routing table.
func TestNoShippedWorkTypeRoutesToAgy(t *testing.T) {
	entries, err := os.ReadDir(shipped.WorkTypesDir(t))
	must(t, err)
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var declaration any
		must(t, json.Unmarshal(shipped.Read(t, filepath.Join("config", "work-types", entry.Name())), &declaration))
		if path, found := namesCLI(declaration, "agy", entry.Name()); found {
			t.Errorf("shipped work type routes to agy at %s", path)
		}
	}
	f := newFixture(t)
	cfg := f.load(t, f.cfg)
	for i, row := range cfg.Routing.Table {
		for _, c := range row.Candidates {
			if c.CLI == contract.CLIAgy {
				t.Errorf("default routing.table[%d] (%s, %s, %s) routes to agy", i, row.WorkType, row.Stage, row.Tier)
			}
		}
	}
	for role, bridge := range cfg.Roles {
		if bridge.DefaultModel != nil && bridge.DefaultModel.CLI == contract.CLIAgy {
			t.Errorf("role %s defaults to agy", role)
		}
	}
}

// namesCLI finds a "cli" member holding cli anywhere in a decoded JSON value.
func namesCLI(value any, cli, path string) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		for key, member := range v {
			if s, ok := member.(string); ok && key == "cli" && s == cli {
				return path + "." + key, true
			}
			if found, ok := namesCLI(member, cli, path+"."+key); ok {
				return found, true
			}
		}
	case []any:
		for _, member := range v {
			if found, ok := namesCLI(member, cli, path+"[]"); ok {
				return found, true
			}
		}
	}
	return "", false
}
