package agy_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

type panicProber struct{ t *testing.T }

func (p panicProber) Usage(context.Context, contract.Account) ([]contract.LimitWindow, error) {
	p.t.Error("usage probe must not be called for a per-candidate model/effort mismatch")
	return nil, nil
}

// AC-2: agy's invalid model selection errors (unsupported --effort on claude-sonnet-5-5, or an unknown model)
// classify as route_incompatible so the retry ladder moves to the next candidate instead of gating, with no
// limit windows, no session and no usage probe.
func TestAgyInvalidModelSelectionIsRouteIncompatible(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		model   string
		wantSub string
	}{
		{"unsupported-effort", "unsupported-effort", "claude-sonnet-5-5", "--effort is not supported"},
		{"unknown-model", "unknown-model", "does-not-exist-model", "invalid model selection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAgy(t)
			f.plan(t, turn{stdout: capture(t, tc.fixture), code: 1})
			job := agyJob(t, f.root, newAccount(t, f.root), tc.model)
			runner := agycli.NewWithUsage(panicProber{t: t})
			got, err := (worker.HostProcess{}).Run(livewait.Context(t), worker.Invocation{
				Job: job, Runner: runner, Stdin: []byte(prompt),
				Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
			})
			must(t, err)
			if got.Result != nil || got.Failure == nil {
				t.Fatalf("result %v, failure %+v; want route_incompatible failure and no candidate", got.Result, got.Failure)
			}
			if got.Failure.Class != contract.FailureClassRouteIncompatible {
				t.Errorf("failure class = %s, want %s", got.Failure.Class, contract.FailureClassRouteIncompatible)
			}
			if got.SessionID != nil {
				t.Errorf("session %q confirmed on failed model selection", *got.SessionID)
			}
			if len(got.LimitWindows) != 0 {
				t.Errorf("limit windows %+v recorded on route_incompatible", got.LimitWindows)
			}
			if got.Failure.Detail == nil || !strings.Contains(*got.Failure.Detail, tc.wantSub) {
				t.Errorf("detail %v does not contain %q", got.Failure.Detail, tc.wantSub)
			}
		})
	}
}
