package step3_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

func TestInvocationCostDecodesAndPreservesUsage(t *testing.T) {
	const endedSchema = "faro/event.v1#/$defs/payload/stage_run_ended"
	example := terminalExample(t)
	for _, tc := range []struct {
		literal, canonical string
	}{
		{"0", "0"},
		{"-0", "0"},
		{"-0.000e+2", "0"},
		{"0.91", "0.91"},
		{"-0.91", ""},
	} {
		t.Run(tc.literal, func(t *testing.T) {
			var payload map[string]any
			if err := json.Unmarshal(mustJSON(t, example), &payload); err != nil {
				t.Fatal(err)
			}
			invocation := payload["invocations"].([]any)[0].(map[string]any)
			invocation["usage"].(map[string]any)["cost_usd"] = json.Number(tc.literal)
			raw := mustJSON(t, payload)
			if tc.canonical == "" {
				if _, err := decode.DecodeWithLimit(endedSchema, raw, 0); err == nil {
					t.Fatal("stage_run.ended decoder accepted a negative cost")
				}
				return
			}
			report := decodeAs[contract.EventPayloadStageRunEnded](t, endedSchema, raw)
			wantUsage := example.Invocations[0].Usage
			wantUsage.CostUSD = ptr(contract.Decimal(tc.canonical))

			w := newWorld(t)
			run := w.toRunning()
			in := w.endedOK(run, contract.StageOutcomeDone)
			in.Payload = report
			expectValidEnvelope(t, in)
			res := w.accept(in)
			if len(report.Invocations) != 1 || !jsonEqual(t, report.Invocations[0].Usage, wantUsage) {
				t.Errorf("decoded invocations = %s, want one row with usage %s",
					mustJSON(t, report.Invocations), mustJSON(t, wantUsage))
			}
			rec := w.run(run)
			if rec.State != contract.StageRunStateSucceeded {
				t.Errorf("valid terminal report did not succeed: %s", describe(in, res.out))
			}
			want := canonicalInvocation(t, example.Invocations[0])
			want.Usage = wantUsage
			if !jsonEqual(t, rec.Invocations, []contract.Invocation{want}) {
				t.Errorf("stored invocations = %s, want the complete invocation with usage %s",
					mustJSON(t, rec.Invocations), mustJSON(t, want.Usage))
			}
		})
	}
}

// INV-13
func TestAttemptSequenceGapFailsClosed(t *testing.T) {
	w := newWorld(t)
	first := w.toRunning()
	sig := w.sig()
	const transient = contract.FailureClassTransient
	res := w.accept(w.endedFail(first, transient, sig, nil))
	second := mustRetry(t, w, res, first, transient, retryWant{attempt: 2, retryAfter: dur(time.Minute), anyResume: true})
	w.rerun(second)
	res = w.accept(w.endedFail(second, transient, sig, nil))
	mustFailureGate(t, w, res, second, transient, sig)
	w.accept(w.answered(w.openGate().ID, "retry", reviewer))
	w.accept(w.claimed("execute"))
	third := w.last()
	newRoute := *w.run(first).Route
	newRoute.AccountID = "spare-account"
	w.accept(w.admittedRoute(third, &newRoute))
	w.accept(w.started(third, w.newLeaseRef(third)))
	w.advance(time.Minute)
	res = w.accept(w.endedFail(third, transient, sig, nil))
	retry := mustRetry(t, w, res, third, transient, retryWant{attempt: 4, retryAfter: dur(time.Minute)})
	w.now = parseTS(t, *w.run(retry).RetryAfter)

	t.Run("intact sequence", func(t *testing.T) {
		full := w.clone()
		full.t = t
		full.reject(full.admitted(retry, false), contract.RejectReasonInvalidTransition)
		in := full.admittedRoute(retry, full.run(third).Route)
		res := full.accept(in)
		onlyCommand(t, res.out, contract.CommandKindStartJob, retry, "")
	})
	t.Run("older attempt on the proposed account", func(t *testing.T) {
		gap := w.clone()
		gap.t = t
		gap.state.Runs = append(gap.state.Runs[:1], gap.state.Runs[3:]...)
		in := gap.admitted(retry, false)
		expectValidEnvelope(t, in)
		if res := gap.try(in); res.err == nil {
			t.Fatalf("missing attempts 2 and 3 must cause an aggregate error, got %s", describe(in, res.out))
		}
	})
	t.Run("historical gap on cancellation", func(t *testing.T) {
		gap := w.clone()
		gap.t = t
		// Attempts 2 through 4 and the failure gate on attempt 2 are all still present.
		gap.state.Runs = gap.state.Runs[1:]
		in := gap.cancelled()
		expectValidEnvelope(t, in)
		if res := gap.try(in); res.err == nil {
			t.Fatalf("missing the first attempt must cause an aggregate error on cancellation, got %s", describe(in, res.out))
		}
	})
}
