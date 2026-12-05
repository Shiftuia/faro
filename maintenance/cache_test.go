package maintenance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
)

// recordingGate is a fake AdmissionGate counting how many times each half runs, so a test can
// check gcToolchainCaches brackets its sweep with the window rather than running outside it.
type recordingGate struct {
	exclusive bool
	beginErr  error
	begins    int
	ends      int
}

func (g *recordingGate) BeginCacheTrim(context.Context) (bool, error) {
	g.begins++
	if g.beginErr != nil {
		return false, g.beginErr
	}
	return g.exclusive, nil
}

func (g *recordingGate) EndCacheTrim() { g.ends++ }

func mustWriteFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestGCToolchainCachesSkipsWithoutExclusiveWindow pins AC-1's skip-while-active: a stage run
// already active (the gate's BeginCacheTrim reporting no exclusive window) leaves the sweep
// skipped, not failed, and the cache untouched.
func TestGCToolchainCachesSkipsWithoutExclusiveWindow(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "go")
	file := filepath.Join(cache, "big.zip")
	mustWriteFile(t, file, 2<<20)
	gate := &recordingGate{exclusive: false}
	m := &Maintenance{cacheDirs: map[string]string{"go": cache}, toolchainCacheMaxMiB: 1, gate: gate}

	trimmed, bytesFreed, failed, err := m.gcToolchainCaches(context.Background())
	if err != nil || trimmed != 0 || bytesFreed != 0 || failed != 0 {
		t.Fatalf("got (%d, %d, %d, %v), want a no-op skip", trimmed, bytesFreed, failed, err)
	}
	if gate.begins != 1 || gate.ends != 0 {
		t.Fatalf("gate calls begins=%d ends=%d, want 1 and 0: a skipped sweep never closes a window it never opened",
			gate.begins, gate.ends)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the skipped sweep touched the cache file: %v", err)
	}
}

// TestGCToolchainCachesBracketsItsSweepWithTheGate pins AC-1's no-admission-while-trimming: the
// sweep's whole removal runs between one BeginCacheTrim and the EndCacheTrim that closes the same
// window, never outside it.
func TestGCToolchainCachesBracketsItsSweepWithTheGate(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "go")
	mustWriteFile(t, filepath.Join(cache, "big.zip"), 2<<20)
	gate := &recordingGate{exclusive: true}
	m := &Maintenance{cacheDirs: map[string]string{"go": cache}, toolchainCacheMaxMiB: 1, gate: gate}

	trimmed, bytesFreed, failed, err := m.gcToolchainCaches(context.Background())
	if err != nil || trimmed != 1 || bytesFreed != 2<<20 || failed != 0 {
		t.Fatalf("got (%d, %d, %d, %v), want the cache trimmed once", trimmed, bytesFreed, failed, err)
	}
	if gate.begins != 1 || gate.ends != 1 {
		t.Fatalf("gate calls begins=%d ends=%d, want exactly one window opened and closed", gate.begins, gate.ends)
	}
}

// TestGCToolchainCachesLeavesAnUnwritableCacheRootsEntriesUnchanged pins K-214's fix: an
// unwritable cache root refuses every one of its entries alike, so GC reports one failure for the
// root and never adds the owner's write bit to an entry it cannot then remove anyway.
func TestGCToolchainCachesLeavesAnUnwritableCacheRootsEntriesUnchanged(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "go")
	entry := filepath.Join(cache, "example.com", "m@v1.0.0")
	mustWriteFile(t, filepath.Join(entry, "m.go"), 2<<20)
	if err := os.Chmod(entry, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cache, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(cache, 0o700)
		_ = os.Chmod(entry, 0o700)
	})
	gate := &recordingGate{exclusive: true}
	m := &Maintenance{cacheDirs: map[string]string{"go": cache}, toolchainCacheMaxMiB: 1, gate: gate}

	trimmed, bytesFreed, failed, err := m.gcToolchainCaches(context.Background())
	if err != nil || trimmed != 0 || bytesFreed != 0 || failed == 0 {
		t.Fatalf("got (%d, %d, %d, %v), want nothing trimmed or freed and the failure counted",
			trimmed, bytesFreed, failed, err)
	}
	info, statErr := os.Lstat(entry)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm() != 0o555 {
		t.Errorf("the cache root's entry mode is now %v, want its original 0o555 unchanged", info.Mode().Perm())
	}
}

// TestGCToolchainCachesReportsTheGateErrorUnavailable: a gate that cannot answer BeginCacheTrim
// fails the sweep unavailable and never opens or closes a window.
func TestGCToolchainCachesReportsTheGateErrorUnavailable(t *testing.T) {
	gate := &recordingGate{beginErr: errors.New("boom")}
	m := &Maintenance{cacheDirs: map[string]string{"go": filepath.Join(t.TempDir(), "go")}, toolchainCacheMaxMiB: 1, gate: gate}

	_, _, _, err := m.gcToolchainCaches(context.Background())
	var failure *dispatch.MaintenanceFailure
	if !errors.As(err, &failure) || failure.Code != contract.EventPayloadCommandFinishedErrorCodeUnavailable {
		t.Fatalf("got err %v, want an unavailable MaintenanceFailure", err)
	}
	if gate.ends != 0 {
		t.Fatalf("ends=%d, want the window never closed since it never opened", gate.ends)
	}
}
