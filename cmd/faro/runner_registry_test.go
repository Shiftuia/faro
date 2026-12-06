package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// stubRunner is a Runner whose token file check is the test's: it proves
// serve validates each account through its own cli's runner.
type stubRunner struct {
	worker.Runner
	refuse  bool
	checked *[]string
}

func (s stubRunner) Secrets(path string) ([]worker.Secret, error) {
	*s.checked = append(*s.checked, path)
	if s.refuse {
		return nil, errors.New("stub runner refuses the token file")
	}
	return []worker.Secret{{Name: "STUB_RUNNER_KEY", Value: "stub"}}, nil
}

// Serve admits a configured cli exactly when the registry the payload builds
// holds a runner for it, and checks each account's token file, a disabled one
// included, through that runner (ADR 0029, ADR 0030): one registry, so a
// runner added to the payload is admitted at startup, and a cli serve admits
// is never missing when a turn starts.
func TestServeAdmitsExactlyTheRegistrysRunners(t *testing.T) {
	built := buildRunners()
	if built[contract.CLISubscription] == nil {
		t.Fatal("the payload registry has no runner for the subscription cli")
	}
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.token")
	if err := os.WriteFile(valid, []byte("CLAUDE_CODE_OAUTH_TOKEN=serve-registry-fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "foreign.token")
	if err := os.WriteFile(foreign, []byte("STUB_RUNNER_KEY=stub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := func(tokenFile string) contract.Config {
		return contract.Config{Routing: contract.ConfigRouting{Accounts: []contract.Account{
			{ID: "primary", CLI: contract.CLISubscription, TokenFile: contract.AbsPath(valid), MaxConcurrent: 1, Enabled: true},
			{ID: "spare", CLI: contract.CLISubscription, TokenFile: contract.AbsPath(tokenFile), MaxConcurrent: 1, Enabled: false},
		}}}
	}
	var checked []string
	for _, tt := range []struct {
		name      string
		tokenFile string
		registry  map[contract.CLI]worker.Runner
		admitted  bool
	}{
		{"payload registry, valid token files", valid, built, true},
		{"payload registry, a disabled account's foreign token file", foreign, built, false},
		{"no runner for the cli", valid, map[contract.CLI]worker.Runner{}, false},
		{"another runner accepts its own token file", foreign,
			map[contract.CLI]worker.Runner{contract.CLISubscription: stubRunner{checked: &checked}}, true},
		{"another runner refuses a token file", valid,
			map[contract.CLI]worker.Runner{contract.CLISubscription: stubRunner{refuse: true, checked: &checked}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checked = nil
			if err := checkRunners(config(tt.tokenFile), tt.registry); (err == nil) != tt.admitted {
				t.Fatalf("checkRunners = %v, want admitted %v", err, tt.admitted)
			}
			if _, stub := tt.registry[contract.CLISubscription].(stubRunner); stub && len(checked) == 0 {
				t.Fatal("the account's runner never checked a token file")
			}
		})
	}
}

// Task 882 AC-1, AC-2: the payload registry holds the Codex runner under the codex cli, so
// serve admits a codex account whose token_file is its CODEX_HOME's auth.json, checked through
// that runner, and refuses one whose login file is not owner-only.
func TestServeAdmitsCodexAccountsByTheirLogin(t *testing.T) {
	built := buildRunners()
	if built[contract.CLICodex] == nil {
		t.Fatal("the payload registry has no runner for the codex cli")
	}
	if built[contract.CLICodex] == built[contract.CLISubscription] {
		t.Fatal("the codex cli reaches the subscription runner")
	}
	login := func(mode os.FileMode) string {
		home := filepath.Join(t.TempDir(), "codex-home")
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		auth := filepath.Join(home, "auth.json")
		body := `{"OPENAI_API_KEY":null,"tokens":{"id_token":"i","access_token":"serve-registry-access","refresh_token":"serve-registry-refresh","account_id":"a"},"last_refresh":"2026-12-06T00:00:00Z"}`
		if err := os.WriteFile(auth, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(auth, mode); err != nil {
			t.Fatal(err)
		}
		return auth
	}
	config := func(tokenFile string) contract.Config {
		return contract.Config{Routing: contract.ConfigRouting{Accounts: []contract.Account{
			{ID: "codex-a", CLI: contract.CLICodex, TokenFile: contract.AbsPath(tokenFile), MaxConcurrent: 2, Enabled: true},
		}}}
	}
	if err := checkRunners(config(login(0o600)), built); err != nil {
		t.Fatalf("checkRunners refused a codex account with an owner-only login: %v", err)
	}
	if err := checkRunners(config(login(0o644)), built); err == nil {
		t.Fatal("checkRunners admitted a codex account whose login is world-readable")
	}
}
