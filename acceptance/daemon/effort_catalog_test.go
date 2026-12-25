package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

const effortCatalogTOML = `[[models]]
id = "claude-sonnet-5-5"
provider = "anthropic"
family = "claude"
label = "Claude Sonnet 5.5"
aliases = []
efforts = { subscription = ["low", "medium", "high", "max"], agy = [] }

[[models]]
id = "gemini-4-neon-high"
provider = "google"
family = "gemini"
label = "Gemini 4 Neon"
aliases = []
efforts = { agy = ["low", "medium", "high", "xhigh"] }

[[models]]
id = "claude-sonnet-5-6"
provider = "anthropic"
family = "claude"
label = "Claude Sonnet 5.6"
aliases = ["sonnet"]
efforts = { subscription = ["low", "medium", "high", "max"], agy = [] }

[[prices]]
model = "claude-sonnet-5-5"
effective_from = "2026-11-24"
source = "https://example.test/pricing"
note = "list price, checked 2026-12-25"
usd_per_mtok = { input = "2", output = "10" }

[[prices]]
model = "gemini-4-neon-high"
effective_from = "2026-11-24"
source = "https://example.test/pricing"
note = "list price, checked 2026-12-25"
usd_per_mtok = { input = "3", output = "15" }

[[prices]]
model = "claude-sonnet-5-6"
effective_from = "2026-12-21"
source = "https://example.test/pricing"
note = "list price, checked 2026-12-25"
usd_per_mtok = { input = "2", output = "10" }
`

func (f *fixture) setupAgyEffortConfig(t *testing.T, candidates []document) {
	t.Helper()
	agyHome := filepath.Join(f.dir, "agy-home")
	must(t, os.MkdirAll(agyHome, 0o700))
	catalogPath := filepath.Join(f.dir, "models.toml")
	put(t, catalogPath, []byte(effortCatalogTOML))
	f.cfg["model_catalog_file"] = catalogPath
	routing := f.cfg["routing"].(document)
	accounts := routing["accounts"].([]any)
	routing["accounts"] = append(accounts, document{
		"id": "agy-owner", "cli": "agy", "token_file": agyHome, "max_concurrent": int64(1), "enabled": true,
	})
	routing["table"] = []document{{
		"work_type": "*", "stage": "*", "tier": "*", "candidates": candidates,
	}}
	f.writeConfig(t)
}

// AC-1: config validation and serve refuse a routing candidate pinning an effort its (cli, model) does not accept,
// and accept effort = "none" for models without effort support and supported efforts for Gemini models on agy.
func TestConfigValidateAndServeRefuseUnsupportedPinnedEffort(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cand  document
		names []string
	}{
		{
			name:  "agy-claude-sonnet-5-5-pins-high",
			cand:  document{"cli": "agy", "model": "claude-sonnet-5-5", "effort": "high"},
			names: []string{"claude-sonnet-5-5", "high"},
		},
		{
			name:  "agy-gemini-4-neon-high-pins-max",
			cand:  document{"cli": "agy", "model": "gemini-4-neon-high", "effort": "max"},
			names: []string{"gemini-4-neon-high", "max"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.setupAgyEffortConfig(t, []document{
				tc.cand,
				{"cli": "subscription", "model": "sonnet", "effort": "high"},
			})
			_, stderr, err := f.cli(t, nil, nil, "config", "validate")
			if err == nil {
				t.Fatalf("config validate accepted unsupported pinned effort %+v", tc.cand)
			}
			for _, n := range tc.names {
				if !strings.Contains(stderr, n) {
					t.Errorf("config validate stderr %q does not name %q", stderr, n)
				}
			}
			got := start(t, faroBinary, f).refuse(t, exitDeadline)
			for _, n := range tc.names {
				if !strings.Contains(got, n) {
					t.Errorf("refused serve output %q does not name %q", got, n)
				}
			}
			if _, err := os.Stat(f.socket); err == nil {
				t.Error("a start refused for an unsupported candidate effort left a socket")
			}
		})
	}

	t.Run("valid-none-and-supported-gemini-high", func(t *testing.T) {
		f := newFixture(t)
		f.setupAgyEffortConfig(t, []document{
			{"cli": "agy", "model": "claude-sonnet-5-5", "effort": "none"},
			{"cli": "agy", "model": "gemini-4-neon-high", "effort": "high"},
			{"cli": "subscription", "model": "sonnet", "effort": "high"},
		})
		stdout, stderr, err := f.cli(t, nil, nil, "config", "validate")
		if err != nil {
			t.Fatalf("config validate refused valid candidates: %v\n%s", err, stderr)
		}
		if strings.TrimSpace(string(stdout)) != "ok" {
			t.Errorf("stdout = %q, want ok", stdout)
		}
	})
}

// AC-1: a SIGHUP reload that introduces a routing candidate pinning an unsupported effort is refused whole and keeps
// the live configuration unchanged.
func TestReloadRefusesUnsupportedPinnedEffortAndKeepsLiveConfig(t *testing.T) {
	f := newFixture(t)
	f.setupAgyEffortConfig(t, []document{
		{"cli": "agy", "model": "claude-sonnet-5-5", "effort": "none"},
		{"cli": "subscription", "model": "sonnet", "effort": "high"},
	})
	p, log := startLogged(t, f)
	applied := latestApplied(t, f)

	routing := f.cfg["routing"].(document)
	routing["table"] = []document{{
		"work_type": "*", "stage": "*", "tier": "*",
		"candidates": []document{
			{"cli": "agy", "model": "claude-sonnet-5-5", "effort": "high"},
			{"cli": "subscription", "model": "sonnet", "effort": "high"},
		},
	}}
	f.writeConfig(t)
	p.reload(t)

	line := p.awaitLog(t, log, "config_reload_failed")
	for _, n := range []string{"claude-sonnet-5-5", "high"} {
		if !strings.Contains(line, n) {
			t.Errorf("config_reload_failed %q does not name %q", line, n)
		}
	}
	var cfg contract.HealthConfig
	p.await(t, "health reporting failed reload", func(ctx context.Context) bool {
		var ok bool
		cfg, ok = healthConfig(t, ctx, f)
		return ok && cfg.LastRead.Outcome == contract.HealthConfigLastReadOutcomeFailed
	})
	want(t, "config.applied seq unchanged", latestApplied(t, f).seq, applied.seq)
	p.terminate(t)
}
