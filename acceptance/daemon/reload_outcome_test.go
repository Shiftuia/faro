package daemon_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 22491: a deployer tells from GET /v1/health (and `faro health`), not from the journal, whether the
// faro.toml it deployed and reloaded was applied, needs a restart or was rejected. The suite README is at its
// line budget, so the defaults for what the brief leaves open are stated here:
//   - live_sha256 is the config_sha256 of the newest config.applied: the configuration faro runs with.
//   - last_read.sha256 is of the raw file bytes; it is null when the file could not be read at all, which
//     fails the reload like any other rejected file.
//   - Each read replaces the last one whole: a valid file after a rejected one leaves no error behind.

// healthConfig is the config block of the running daemon's health answer, read through the Unix socket.
func healthConfig(t *testing.T, ctx context.Context, f *fixture) (contract.HealthConfig, bool) {
	t.Helper()
	resp, err := request(t, ctx, unixClient(t, f.socket), http.MethodGet, "http://faro/v1/health", "", nil)
	if err != nil {
		return contract.HealthConfig{}, false
	}
	return readDocument(t, "health", response(t, resp, nil, http.StatusOK)).(*contract.Health).Config, true
}

// awaitLastRead waits until the health answer reports a read of the file whose bytes have sha read (nil: a
// file that could not be read) and returns that config block.
func (p *child) awaitLastRead(t *testing.T, f *fixture, read *string) contract.HealthConfig {
	t.Helper()
	var cfg contract.HealthConfig
	p.await(t, "health naming the last read file", func(ctx context.Context) bool {
		var ok bool
		cfg, ok = healthConfig(t, ctx, f)
		got := cfg.LastRead.SHA256
		return ok && (read == nil && got == nil || read != nil && got != nil && string(*got) == *read)
	})
	return cfg
}

func fileDigest(t *testing.T, f *fixture) *string {
	t.Helper()
	sum := digest(readFile(t, f.configPath))
	return &sum
}

func readAt(t *testing.T, cfg contract.HealthConfig) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, string(cfg.LastRead.At))
	if err != nil {
		t.Fatalf("last_read.at %q is not RFC 3339: %v", cfg.LastRead.At, err)
	}
	return at
}

func wantRead(t *testing.T, cfg contract.HealthConfig, outcome contract.HealthConfigLastReadOutcome, fields ...string) {
	t.Helper()
	want(t, "last_read.outcome", cfg.LastRead.Outcome, outcome)
	if !slices.Equal(cfg.LastRead.RestartFields, fields) {
		t.Errorf("last_read.restart_fields = %q, want %q", cfg.LastRead.RestartFields, fields)
	}
	if outcome != contract.HealthConfigLastReadOutcomeFailed && cfg.LastRead.Error != nil {
		t.Errorf("last_read.error = %q on a %s read, want null", *cfg.LastRead.Error, outcome)
	}
}

// Task 22491 AC-1, AC-2: at start the config block names the file faro started with, read in full and in force:
// outcome started with no restart field and no error, the sha256 of the file's raw bytes, and live_sha256 the
// config_sha256 config.applied records. `faro health` prints the same closed document.
func TestHealthConfigAtStartNamesTheFileFaroStartedWith(t *testing.T) {
	f := newFixture(t)
	p, _ := startLogged(t, f)

	cfg := readDocument(t, "health", f.cliOK(t, nil, nil, "health")).(*contract.Health).Config
	wantRead(t, cfg, contract.HealthConfigLastReadOutcomeStarted)
	if cfg.LastRead.SHA256 == nil || string(*cfg.LastRead.SHA256) != *fileDigest(t, f) {
		t.Errorf("last_read.sha256 = %v, want the sha256 of the file's bytes %s", cfg.LastRead.SHA256, *fileDigest(t, f))
	}
	want(t, "live_sha256", string(cfg.LiveSHA256), latestApplied(t, f).SHA256)
	readAt(t, cfg)
	p.terminate(t)
}

// Task 22491 AC-2: a reload that applies the whole file reports reloaded for the new file's bytes, and
// live_sha256 moves to the config_sha256 of the config.applied it recorded.
func TestHealthConfigAfterACleanReloadIsReloaded(t *testing.T) {
	f := newFixture(t)
	p, _ := startLogged(t, f)
	started, _ := healthConfig(t, t.Context(), f)

	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	cfg := p.awaitLastRead(t, f, fileDigest(t, f))
	p.awaitAccounts(t, f, primaryAccount, spareAccount)

	wantRead(t, cfg, contract.HealthConfigLastReadOutcomeReloaded)
	now, _ := healthConfig(t, t.Context(), f)
	want(t, "live_sha256 after the reload", string(now.LiveSHA256), latestApplied(t, f).SHA256)
	if now.LiveSHA256 == started.LiveSHA256 {
		t.Errorf("live_sha256 %s did not move after a reload that added an account", now.LiveSHA256)
	}
	if readAt(t, cfg).Before(readAt(t, started)) {
		t.Errorf("the reload's last_read.at %s is before the start's %s", cfg.LastRead.At, started.LastRead.At)
	}
	p.terminate(t)
}

// Task 22491 AC-2: a file whose restart-only fields differ reports needs_restart naming exactly those fields by
// dotted path, in order, and the rest of it is applied as before: the new account is routable and live_sha256
// is the config.applied that holds it beside the fields as they run.
func TestHealthConfigNeedsRestartNamesTheFieldsAndAppliesTheRest(t *testing.T) {
	f := newFixture(t)
	p, _ := startLogged(t, f)
	started, _ := healthConfig(t, t.Context(), f)

	f.cfg["server"].(document)["unix_socket"] = filepath.Join(f.dir, "api", "moved.sock")
	f.cfg["limits"].(document)["agent_slots"] = int64(7)
	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	cfg := p.awaitLastRead(t, f, fileDigest(t, f))
	p.awaitAccounts(t, f, primaryAccount, spareAccount)

	wantRead(t, cfg, contract.HealthConfigLastReadOutcomeNeedsRestart, "limits.agent_slots", "server.unix_socket")
	now, _ := healthConfig(t, t.Context(), f)
	applied := latestApplied(t, f)
	want(t, "live_sha256 after a partly applied reload", string(now.LiveSHA256), applied.SHA256)
	if now.LiveSHA256 == started.LiveSHA256 {
		t.Errorf("live_sha256 %s did not move although the account was applied", now.LiveSHA256)
	}
	want(t, "accounts config.applied records", strings.Join(configuredAccounts(applied.Config), ","), primaryAccount+","+spareAccount)
	p.terminate(t)
}

// Task 22491 AC-2: a file the reload rejects (one that fails validation, one that cannot be read) reports failed
// with the reason, no restart field, and live_sha256 still the config in force, which no new config.applied
// replaced. The next valid file reads reloaded with no error left from the rejected one.
func TestHealthConfigRejectedFileIsFailedAndKeepsTheLiveConfig(t *testing.T) {
	for _, tc := range []struct{ name, detail string }{
		{"unknown_key", "unknown_reload_setting"},
		{"unreadable", "config.toml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p, _ := startLogged(t, f)
			started, _ := healthConfig(t, t.Context(), f)
			applied := latestApplied(t, f)

			var read *string
			switch tc.name {
			case "unknown_key":
				f.cfg["unknown_reload_setting"] = true
				f.setAccounts(t, f.spareAccountDoc(t))
				read = fileDigest(t, f)
			case "unreadable":
				must(t, os.Remove(f.configPath))
				read = nil
			}
			p.reload(t)
			cfg := p.awaitLastRead(t, f, read)

			wantRead(t, cfg, contract.HealthConfigLastReadOutcomeFailed)
			if cfg.LastRead.Error == nil || !strings.Contains(*cfg.LastRead.Error, tc.detail) {
				t.Errorf("last_read.error = %v, want the reason naming %q", cfg.LastRead.Error, tc.detail)
			}
			want(t, "live_sha256 after a rejected reload", cfg.LiveSHA256, started.LiveSHA256)
			want(t, "newest config.applied after a rejected reload", latestApplied(t, f).seq, applied.seq)
			want(t, "queue accounts after a rejected reload", strings.Join(accountIDs(readQueue(t, f)), ","), primaryAccount)

			delete(f.cfg, "unknown_reload_setting")
			f.setAccounts(t, f.spareAccountDoc(t))
			p.reload(t)
			again := p.awaitLastRead(t, f, fileDigest(t, f))
			wantRead(t, again, contract.HealthConfigLastReadOutcomeReloaded)
			p.awaitAccounts(t, f, primaryAccount, spareAccount)
			p.terminate(t)
		})
	}
}
