package daemon_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 50935 (AC-2, AC-3): SIGHUP reloads [[repos]] check_cpu_tokens and check_mem_mib without a restart,
// refuses a value above [capacity.check] keeping the live config intact, and reloads a clear back to absent.
func TestReloadAppliesRepoCheckSizeAndRefusesAboveCeiling(t *testing.T) {
	f := newFixture(t)
	f.cfg["capacity"].(document)["check"] = document{"cpu_tokens": int64(6), "mem_mib": int64(7168)}
	f.writeConfig(t)

	p, log := startLogged(t, f)
	repo0 := f.cfg["repos"].([]any)[0].(document)
	if r := latestApplied(t, f).Config.Repos[0]; r.CheckCPUTokens != nil || r.CheckMemMiB != nil {
		t.Fatalf("initial repo check size = (%v, %v), want (nil, nil)", r.CheckCPUTokens, r.CheckMemMiB)
	}

	// Setting check_cpu_tokens and check_mem_mib reloads cleanly with no restart-only field.
	repo0["check_cpu_tokens"] = int64(4)
	repo0["check_mem_mib"] = int64(4096)
	f.writeConfig(t)
	p.reload(t)
	cfg := p.awaitLastRead(t, f, fileDigest(t, f))
	wantRead(t, cfg, contract.HealthConfigLastReadOutcomeReloaded)
	applied := latestApplied(t, f)
	want(t, "live_sha256 after sizing reload", string(cfg.LiveSHA256), applied.SHA256)
	r0 := applied.Config.Repos[0]
	if r0.CheckCPUTokens == nil || *r0.CheckCPUTokens != 4 || r0.CheckMemMiB == nil || *r0.CheckMemMiB != 4096 {
		t.Fatalf("reloaded repo check size = (%v, %v), want (4, 4096)", r0.CheckCPUTokens, r0.CheckMemMiB)
	}
	if line := logLine(t, log, "config_reload_needs_restart"); line != "" {
		t.Errorf("clean repo check-size reload logged restart needed: %q", line)
	}

	// Raising check_cpu_tokens above [capacity.check].cpu_tokens is refused and keeps the live config.
	repo0["check_cpu_tokens"] = int64(7)
	f.writeConfig(t)
	p.reload(t)
	failed := p.awaitLastRead(t, f, fileDigest(t, f))
	wantRead(t, failed, contract.HealthConfigLastReadOutcomeFailed)
	if failed.LastRead.Error == nil || !strings.Contains(*failed.LastRead.Error, "check_cpu_tokens") {
		t.Errorf("last_read.error = %v, want refusal naming check_cpu_tokens", failed.LastRead.Error)
	}
	want(t, "live_sha256 unchanged after rejected reload", string(failed.LiveSHA256), applied.SHA256)
	want(t, "config.applied seq unchanged after rejected reload", latestApplied(t, f).seq, applied.seq)

	// Clearing both fields back to absent reloads cleanly.
	delete(repo0, "check_cpu_tokens")
	delete(repo0, "check_mem_mib")
	f.writeConfig(t)
	p.reload(t)
	cleared := p.awaitLastRead(t, f, fileDigest(t, f))
	wantRead(t, cleared, contract.HealthConfigLastReadOutcomeReloaded)
	if r := latestApplied(t, f).Config.Repos[0]; r.CheckCPUTokens != nil || r.CheckMemMiB != nil {
		t.Fatalf("cleared repo check size = (%v, %v), want (nil, nil)", r.CheckCPUTokens, r.CheckMemMiB)
	}
	p.terminate(t)
}
