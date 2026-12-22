package agy_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

const (
	sonnetModel   = "claude-sonnet-5-5"
	fiveHourReset = "2026-12-23T00:34:33Z"
	weeklyReset   = "2026-12-27T17:07:23Z"
)

// The runner accepts the same port as the hourly usage reader.
func usageRunner(probe quota.Prober) worker.Runner {
	return agycli.NewWithUsage(probe)
}

// The first process replays the turn. Only an unresolved end may start the
// second process, using the same account and the real usage parser.
func quotaTurn(t *testing.T, model string, p turn, usage []byte, wantProbe bool) worker.InvocationResult {
	t.Helper()
	f := newFakeAgy(t)
	a := newAccount(t, f.root)
	job := agyJob(t, f.root, a, model)
	f.plan(t, p)
	var runner worker.Runner = agycli.New()
	if usage != nil {
		f.plan(t, turn{stdout: usage})
		runner = usageRunner(agycli.NewUsageProbe())
	}
	got, err := worker.HostProcess{}.Run(livewait.Context(t), worker.Invocation{
		Job: job, Runner: runner, Stdin: []byte(prompt),
	})
	must(t, err)
	if !wantProbe {
		if f.calls(t) != 1 {
			t.Error("a decided turn started a usage process")
		}
	} else if f.calls(t) != 2 || !slices.Equal(f.argv(t, 2), []string{"usage", "--json"}) || f.field(t, 2, "home") != a.home {
		t.Error("expected exactly one usage lookup under the turn's account home")
	}
	return got
}

func resultError(t *testing.T, message string) turn {
	t.Helper()
	p := errorTurn(t, "agy-error-3p-limit", nil)
	p.stdout = bytes.Replace(p.stdout, []byte(`"response":""`), []byte(`"error":"`+message+`"`), 1)
	return p
}

func checkPoolReset(t *testing.T, got worker.InvocationResult, pool, reset string) {
	t.Helper()
	if len(got.LimitWindows) != 1 {
		t.Fatalf("want one pool limit, got %+v", got.LimitWindows)
	}
	w := got.LimitWindows[0]
	assertLimitWindow(t, w, pool, "limit", contract.LimitWindowStatusRejected, -1, reset)
	at := got.Failure.ResetsAt
	if (at == nil) != (w.ResetsAt == nil) || at != nil && *at != *w.ResetsAt {
		t.Error("failure and pool disagree on reset")
	}
}

func TestAgyExhaustedWindowsDecideUnexplainedFailuresByPool(t *testing.T) {
	five := usageCapture(t, "usage-3p-5h-derived.json")
	weekly := usageCapture(t, "usage-v1.5.31.json")
	both := bytes.Replace(five, []byte(`"remaining_fraction": 0.5`),
		[]byte(`"remaining_fraction": 0, "reset_time": "`+weeklyReset+`"`), 1)
	unknown := bytes.Replace(both, []byte(`, "reset_time": "`+fiveHourReset+`"`), nil, 1)
	thirdWeekly := bytes.Replace(both, []byte(`"remaining_fraction": 0, "reset_time": "`+fiveHourReset+`"`),
		[]byte(`"remaining_fraction": 0.9`), 1)
	geminiFive := bytes.ReplaceAll(five, []byte("3p-"), []byte("gemini-"))
	future := bytes.ReplaceAll(five, []byte("5h"), []byte("daily"))
	bare := errorTurn(t, "agy-error-3p-limit", nil)
	for _, tc := range []struct {
		name, model, pool, reset string
		turn                     turn
		reply                    []byte
	}{
		{"five hour without explanation", sonnetModel, "3p", fiveHourReset, bare, five},
		{"five hour without result", "gpt-5", "3p", fiveHourReset, errorTurn(t, "truncated", nil), five},
		{"weekly with unfamiliar message", geminiModel, "gemini", "2026-12-20T17:07:23Z", resultError(t, "turn refused"), weekly},
		{"Gemini five hour", geminiModel, "gemini", fiveHourReset, bare, geminiFive},
		{"unfamiliar window", sonnetModel, "3p", fiveHourReset, bare, future},
		{"weekly alone", claudeModel, "3p", weeklyReset, bare, thirdWeekly},
		{"both exhausted", sonnetModel, "3p", weeklyReset, bare, both},
		{"one reset unknown", sonnetModel, "3p", "", bare, unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quotaTurn(t, tc.model, tc.turn, tc.reply, true)
			f := got.Failure
			if got.Result != nil || f == nil || f.Class != contract.FailureClassLimit || f.HTTPStatus != nil {
				t.Fatalf("want a usage-derived limit without HTTP status, got %+v", f)
			}
			checkPoolReset(t, got, tc.pool, tc.reset)
			if f.Detail == nil || strings.TrimSpace(*f.Detail) == "" {
				t.Error("usage-derived limit has no reason")
			}
		})
	}
}

func TestAgyUsageLimitTextStaysALimitWithOrWithoutAReset(t *testing.T) {
	const message = "5-hour third-party usage limit reached"
	for _, tc := range []struct{ name, reason, reset string }{
		{"lookup failed", "unreadable", ""},
		{"lookup supplies reset", "", fiveHourReset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := usageCapture(t, "usage-3p-5h-derived.json")
			if tc.reset == "" {
				reply = []byte("{\n")
			}
			got := quotaTurn(t, sonnetModel, resultError(t, message), reply, true)
			f := got.Failure
			if f == nil || f.Class != contract.FailureClassLimit || got.Result != nil {
				t.Fatalf("usage limit text lost, got %+v", f)
			}
			checkPoolReset(t, got, "3p", tc.reset)
			if f.Detail == nil || !strings.Contains(*f.Detail, message) || !strings.Contains(*f.Detail, tc.reason) {
				t.Error("failure omits the CLI error or the lookup failure")
			}
		})
	}
}

func TestAgyUnexplainedFailureNeedsEvidenceFromItsOwnPool(t *testing.T) {
	bare := errorTurn(t, "agy-error-3p-limit", nil)
	for _, tc := range []struct {
		name, model, reason string
		reply               []byte
	}{
		{"only Gemini exhausted", sonnetModel, "", usageCapture(t, "usage-v1.5.31.json")},
		{"unknown pool", "other-model", "", usageCapture(t, "usage-3p-5h-derived.json")},
		{"refused", sonnetModel, "refused", []byte(`{"status":"ERROR"}` + "\n")},
		{"unreadable", sonnetModel, "unreadable", []byte("{\n")},
		{"no source", sonnetModel, "usage", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quotaTurn(t, tc.model, bare, tc.reply, tc.reply != nil && tc.model == sonnetModel)
			f := got.Failure
			if f == nil || f.Class != contract.FailureClassProtocolError || f.ResetsAt != nil || len(got.LimitWindows) != 0 {
				t.Fatalf("expected protocol_error without a pool rejection, got %+v", f)
			}
			if f.Detail == nil || strings.TrimSpace(*f.Detail) == "" || !strings.Contains(strings.ToLower(*f.Detail), tc.reason) {
				t.Errorf("no explanation of failure (%s)", tc.name)
			}
		})
	}
}

func TestAgyDecidedTurnsDoNotConsultUsage(t *testing.T) {
	line := stderrCapture(t, "agy-error-3p-limit")
	untyped := resultError(t, "turn refused")
	untyped.stderr = line
	statusOnly := bytes.Replace(line, []byte("RESOURCE_EXHAUSTED (code 429): 5-hour third-party usage limit reached."), []byte("Turn refused."), 1)
	success := succeed(t, researchBody(t))
	success.stderr = line
	for _, tc := range []struct {
		name  string
		p     turn
		class contract.FailureClass
	}{
		{"success", success, ""},
		{"auth before stderr", errorTurn(t, "auth-required", line), contract.FailureClassAuth},
		{"explicit status", errorTurn(t, "agy-error-not-found", stderrCapture(t, "agy-error-not-found")), contract.FailureClassProtocolError},
		{"stated reset", errorTurn(t, "capacity-exhausted", nil), contract.FailureClassLimit},
		{"status types the line", errorTurn(t, "agy-error-3p-limit", statusOnly), contract.FailureClassLimit},
		{"stderr without result", errorTurn(t, "truncated", line), contract.FailureClassLimit},
		{"stderr after untyped text", untyped, contract.FailureClassLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quotaTurn(t, sonnetModel, tc.p, usageCapture(t, "usage-3p-5h-derived.json"), false)
			if tc.class == "" {
				if got.Failure != nil || got.Result == nil {
					t.Error("success lost to stderr")
				}
				return
			}
			f := got.Failure
			if f == nil || f.Class != tc.class || f.Detail == nil || strings.TrimSpace(*f.Detail) == "" {
				t.Fatalf("want %s with a diagnosis, got %+v", tc.class, f)
			}
			if bytes.Equal(tc.p.stderr, line) && tc.class == contract.FailureClassLimit && !strings.Contains(*f.Detail, "5-hour third-party usage limit reached") {
				t.Error("diagnosis lost the CLI's short_error")
			}
			if tc.class == contract.FailureClassLimit && (f.ResetsAt == nil || f.HTTPStatus == nil || *f.HTTPStatus != 429) {
				t.Error("the stated limit lost its reset or HTTP status")
			}
		})
	}
}

// The scripted silent process can only end by its watchdog. Neither watchdog
// needs a usage lookup, even if the account has an exhausted bucket.
func TestAgyWatchdogEndsSkipUsage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wall, stall int
		class       contract.FailureClass
	}{
		{"stall", 30, 1, contract.FailureClassStalled},
		{"wall", 1, 30, contract.FailureClassBudgetExhausted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAgy(t)
			job := agyJob(t, f.root, newAccount(t, f.root), sonnetModel)
			job.Timeouts.WallS, job.Timeouts.StallS = tc.wall, tc.stall
			f.plan(t, agyTurn(t, runnertest.Hang))
			f.plan(t, turn{stdout: usageCapture(t, "usage-3p-5h-derived.json")})
			got, err := worker.HostProcess{}.Run(livewait.Context(t), worker.Invocation{
				Job: job, Runner: usageRunner(agycli.NewUsageProbe()), Stdin: []byte(prompt),
			})
			must(t, err)
			if got.Failure == nil || got.Failure.Class != tc.class || f.calls(t) != 1 {
				t.Errorf("want %s without a lookup, got %+v in %d processes", tc.class, got.Failure, f.calls(t))
			}
		})
	}
}
