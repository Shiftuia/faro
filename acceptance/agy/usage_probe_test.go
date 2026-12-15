package agy_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
)

// Task 58870 (AC-2): agy's usage probe adapter implements core/quota.Prober by running `agy usage --json`
// with HOME set to the account's home (TokenFile), AGY_CLI_DISABLE_AUTO_UPDATE=true and PATH alone.
// It decodes only status and command.data.groups[].buckets[] (no free text is ever stored), maps
// remaining_fraction to used_pct, handles disabled buckets and absent reset_time, keeps unknown bucket
// ids as data (no allowlist), drops invalid buckets, and returns typed *quota.Failure reasons
// ("unreachable", "refused", "unreadable").
//
// Required symbols:
//   - core/quota.Prober: interface { Usage(ctx context.Context, account contract.Account) ([]contract.LimitWindow, error) }
//   - core/quota.Failure: struct { Reason ...; Err error } with Reason string values "unreachable", "refused", "unreadable"
//   - adapters/agycli.NewUsageProbe() *agycli.UsageProbe (implementing quota.Prober)

var _ quota.Prober = (*agycli.UsageProbe)(nil)

func usageAccount(id, home string) contract.Account {
	return contract.Account{
		ID: contract.Key(id), CLI: contract.CLIAgy, Enabled: true, MaxConcurrent: 2,
		TokenFile: contract.AbsPath(home),
	}
}

func usageCapture(t *testing.T, name string) []byte {
	t.Helper()
	raw := read(t, filepath.Join("..", "..", "testdata", "agy", name))
	return append(bytes.TrimRight(raw, "\n"), '\n')
}

// assertLimitWindow checks one window; negative wantPct expects UsedPct == nil.
func assertLimitWindow(t *testing.T, w contract.LimitWindow, wantPool, wantWin string, wantStatus contract.LimitWindowStatus, wantPct float64, wantReset string) {
	t.Helper()
	if w.Pool == nil || *w.Pool != wantPool {
		t.Errorf("%s/%s: pool = %v, want %q", wantPool, wantWin, w.Pool, wantPool)
	}
	if w.Window != wantWin {
		t.Errorf("%s/%s: window = %q, want %q", wantPool, wantWin, w.Window, wantWin)
	}
	if w.Status == nil || *w.Status != wantStatus {
		t.Errorf("%s/%s: status = %v, want %q", wantPool, wantWin, w.Status, wantStatus)
	}
	switch {
	case wantPct < 0 && w.UsedPct != nil:
		t.Errorf("%s/%s: used_pct = %q, want nil", wantPool, wantWin, *w.UsedPct)
	case wantPct >= 0:
		if w.UsedPct == nil {
			t.Errorf("%s/%s: used_pct = nil, want %v", wantPool, wantWin, wantPct)
		} else if got, err := strconv.ParseFloat(string(*w.UsedPct), 64); err != nil || got != wantPct {
			t.Errorf("%s/%s: used_pct = %q, want %v", wantPool, wantWin, *w.UsedPct, wantPct)
		}
	}
	switch {
	case wantReset == "" && w.ResetsAt != nil:
		t.Errorf("%s/%s: resets_at = %q, want nil", wantPool, wantWin, *w.ResetsAt)
	case wantReset != "":
		if w.ResetsAt == nil {
			t.Errorf("%s/%s: resets_at = nil, want %q", wantPool, wantWin, wantReset)
			return
		}
		got, err := time.Parse(time.RFC3339Nano, string(*w.ResetsAt))
		want, err2 := time.Parse(time.RFC3339Nano, wantReset)
		if err != nil || err2 != nil || !got.Equal(want) {
			t.Errorf("%s/%s: resets_at = %q, want instant %q", wantPool, wantWin, *w.ResetsAt, wantReset)
		}
	}
}

// AC-2: the verbatim agy 1.5.31 capture produces exactly the four expected windows, runs `agy usage --json`
// with HOME set to the account's home and AGY_CLI_DISABLE_AUTO_UPDATE=true, and leaks no host credentials.
func TestAgyUsageProbeParsesPinnedCaptureAndSetsAccountHome(t *testing.T) {
	f := newFakeAgy(t)
	a := newAccount(t, f.root)
	f.plan(t, turn{stdout: usageCapture(t, "usage-v1.5.31.json")})

	windows, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", a.home))
	must(t, err)
	if len(windows) != 4 {
		t.Fatalf("got %d windows (%+v), want 4", len(windows), windows)
	}
	assertLimitWindow(t, windows[0], "gemini", "weekly", contract.LimitWindowStatusRejected, 100, "2026-12-20T17:07:23Z")
	assertLimitWindow(t, windows[1], "gemini", "5h", contract.LimitWindowStatusAllowed, -1, "")
	assertLimitWindow(t, windows[2], "3p", "weekly", contract.LimitWindowStatusAllowed, 17.3, "2026-12-15T13:24:18Z")
	assertLimitWindow(t, windows[3], "3p", "5h", contract.LimitWindowStatusAllowed, 0, "")

	if argv := f.argv(t, 1); !slices.Equal(argv, []string{"usage", "--json"}) {
		t.Errorf("argv = %q, want [usage --json]", argv)
	}
	if home := f.field(t, 1, "home"); home != a.home {
		t.Errorf("HOME = %q, want account home %q", home, a.home)
	}
	if off := f.field(t, 1, "auto-update-off"); off != "true" {
		t.Errorf("AGY_CLI_DISABLE_AUTO_UPDATE = %q, want true", off)
	}
	if present := strings.Fields(f.field(t, 1, "env-present")); len(present) > 0 {
		t.Errorf("usage probe inherited host env %q", present)
	}
}

func assertProbeFailure(t *testing.T, err error, wantReason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Usage succeeded, want *quota.Failure with reason %q", wantReason)
	}
	var fail *quota.Failure
	if !errors.As(err, &fail) {
		t.Fatalf("error %T (%v) is not *quota.Failure", err, err)
	}
	if string(fail.Reason) != wantReason {
		t.Errorf("failure reason = %q, want %q (err: %v)", fail.Reason, wantReason, err)
	}
}

// AC-2: non-SUCCESS status is refused, missing command.data or zero usable buckets is unreadable,
// non-zero exit or missing binary is unreachable, invalid token_file spawns nothing, and unknown bucket
// ids are kept as data while malformed buckets are dropped.
func TestAgyUsageProbeHandlesEdgeCasesAndTypedFailures(t *testing.T) {
	t.Run("typed failures", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			stdout string
			code   int
			reason string
		}{
			{"status error", `{"status":"ERROR","error":"signed out"}` + "\n", 0, "refused"},
			{"missing command", `{"status":"SUCCESS"}` + "\n", 0, "unreadable"},
			{"missing command data", `{"status":"SUCCESS","command":{"name":"usage"}}` + "\n", 0, "unreadable"},
			{"malformed json", `{not json` + "\n", 0, "unreadable"},
			{"no usable buckets", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[{"id":"x-a","window":"five-hour","remaining_fraction":0.5},{"id":"x-b","window":"daily","remaining_fraction":1.2}]}]}}}` + "\n", 0, "unreadable"},
			{"nonzero exit", `{"status":"SUCCESS"}` + "\n", 1, "unreachable"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newFakeAgy(t)
				a := newAccount(t, f.root)
				f.plan(t, turn{stdout: []byte(tc.stdout), code: tc.code})
				_, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", a.home))
				assertProbeFailure(t, err, tc.reason)
			})
		}
	})

	t.Run("missing binary is unreachable", func(t *testing.T) {
		unixOnly(t)
		emptyDir := t.TempDir()
		home := newAccount(t, emptyDir).home
		t.Setenv("PATH", emptyDir)
		_, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", home))
		assertProbeFailure(t, err, "unreachable")
	})

	t.Run("relative token_file spawns nothing", func(t *testing.T) {
		f := newFakeAgy(t)
		_, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", "relative/home"))
		if err == nil {
			t.Fatal("expected error for relative token_file")
		}
		if f.calls(t) != 0 {
			t.Errorf("spawned %d processes for relative token_file, want 0", f.calls(t))
		}
	})

	t.Run("unknown bucket ids kept and invalid buckets dropped", func(t *testing.T) {
		f := newFakeAgy(t)
		a := newAccount(t, f.root)
		payload := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[` +
			`{"id":"x-daily","window":"daily","remaining_fraction":0.5},` +
			`{"id":"GEMINI-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-20T17:07:23+02:00"},` +
			`{"id":"3p-5h","window":"5h","disabled":true,"remaining_fraction":0,"reset_time":"2026-12-20T17:07:23Z"},` +
			`{"id":"bad-dashed","window":"five-hour","remaining_fraction":0.5},` +
			`{"id":"bad-over","window":"daily","remaining_fraction":1.2},` +
			`{"id":"bad-neg","window":"daily","remaining_fraction":-0.1},` +
			`{"id":"bad-missing","window":"daily"},` +
			`{"id":"bad-reset","window":"daily","remaining_fraction":0.5,"reset_time":"tomorrow"},` +
			`{"id":"nodash","window":"daily","remaining_fraction":0.5}` +
			`]}]}}}` + "\n"
		f.plan(t, turn{stdout: []byte(payload)})
		windows, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", a.home))
		must(t, err)
		if len(windows) != 3 {
			t.Fatalf("got %d windows (%+v), want 3 valid buckets", len(windows), windows)
		}
		assertLimitWindow(t, windows[0], "x", "daily", contract.LimitWindowStatusAllowed, 50, "")
		assertLimitWindow(t, windows[1], "gemini", "weekly", contract.LimitWindowStatusRejected, 100, "2026-12-20T15:07:23Z")
		assertLimitWindow(t, windows[2], "3p", "5h", contract.LimitWindowStatusAllowed, -1, "")
	})
}

// AC-2: the pool prefixes produced by the usage probe on the pinned capture equal the pool names
// reported by agy limit turns on Gemini and Claude/GPT models, so turn 429s and probes share one pool.
func TestAgyUsageProbePoolsMatchTurnLimitPools(t *testing.T) {
	f := newFakeAgy(t)
	a := newAccount(t, f.root)
	f.plan(t, turn{stdout: usageCapture(t, "usage-v1.5.31.json")})
	probed, err := agycli.NewUsageProbe().Usage(livewait.Context(t), usageAccount("agy-varya", a.home))
	must(t, err)
	var probePools []string
	for _, w := range probed {
		if w.Pool != nil && !slices.Contains(probePools, *w.Pool) {
			probePools = append(probePools, *w.Pool)
		}
	}
	var turnPools []string
	for _, model := range []string{geminiModel, claudeModel} {
		got := limitOfModel(t, "quota-exhausted", model)
		if w := got.LimitWindows[0]; w.Pool != nil && !slices.Contains(turnPools, *w.Pool) {
			turnPools = append(turnPools, *w.Pool)
		}
	}
	slices.Sort(probePools)
	slices.Sort(turnPools)
	if !slices.Equal(probePools, turnPools) {
		t.Fatalf("usage probe pools %v != turn limit pools %v", probePools, turnPools)
	}
}
