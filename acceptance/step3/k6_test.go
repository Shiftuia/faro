package step3_test

// K-6 (spec 0006l, brief f3-k6): a limit failure reclassified as protocol_error drops the worker's signature.

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// TestK6ReclassifiedLimitDropsSignature — AC-1: a limit with no resets_at, or one at or before ts, is stored as
// failed/protocol_error with a null signature and opens a gate without a signature.
func TestK6ReclassifiedLimitDropsSignature(t *testing.T) {
	cases := map[string]*time.Duration{"no resets_at": nil, "resets_at = ts": dur(0), "past": dur(-time.Hour)}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			var reset *time.Time
			if d != nil {
				reset = ptr(w.now.Add(*d))
			}
			res := w.accept(w.endedFail(run, contract.FailureClassLimit, w.sig(), reset))
			mustFailureGateNoSignature(t, w, res, run, contract.FailureClassProtocolError)
			mustStoredFailure(t, w, run, contract.FailureClassProtocolError, nil)
			if d := w.run(run).FailureDetail; d == nil || !strings.HasPrefix(*d, "limit with no reset ahead") {
				t.Error("the run does not explain why the limit became a protocol error")
			}
		})
	}
}

// TestK6FutureResetKeepsSignature — AC-2: a limit with resets_at > ts stays limit, keeps the signature, retries.
func TestK6FutureResetKeepsSignature(t *testing.T) {
	w := newWorld(t)
	run := w.toRunning()
	sig := w.sig()
	res := w.accept(w.endedFail(run, contract.FailureClassLimit, sig, ptr(w.now.Add(time.Hour))))
	mustRetry(t, w, res, run, contract.FailureClassLimit, retryWant{attempt: 2, retryAfter: dur(time.Hour), resumedFrom: true})
	mustStoredFailure(t, w, run, contract.FailureClassLimit, &sig)
}

// TestK6OtherClassesKeepSignature — AC-3: a direct protocol_error and other classes keep the worker's signature on
// the run and on the gate, and the reported payload is not mutated by the core.
func TestK6OtherClassesKeepSignature(t *testing.T) {
	cases := []struct {
		class contract.FailureClass
		gate  bool
	}{
		{contract.FailureClassProtocolError, true},
		{contract.FailureClassAuth, true},
		{contract.FailureClassInvalidOutput, false},
		{contract.FailureClassTransient, false},
	}
	for _, c := range cases {
		t.Run(string(c.class), func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			sig := w.sig()
			in := w.endedFail(run, c.class, sig, nil)
			before := mustJSON(t, in.Payload)
			res := w.accept(in)
			if after := mustJSON(t, res.in.Payload); !bytes.Equal(before, after) {
				t.Fatalf("reported payload mutated:\nbefore %s\nafter  %s", before, after)
			}
			mustStoredFailure(t, w, run, c.class, &sig)
			if c.gate {
				mustFailureGate(t, w, res, run, c.class, sig)
			} else if len(derivedOf[contract.EventPayloadStageRunCreated](res.out)) != 1 {
				t.Fatalf("%s: want a retry, got %v", c.class, describe(res.in, res.out))
			}
		})
	}
}

// TestK6ReclassifiedLimitDoesNotMutateReport — before-state oracle: the reclassification is the core's decision and
// leaves the reported payload (class limit, worker signature) as it came in.
func TestK6ReclassifiedLimitDoesNotMutateReport(t *testing.T) {
	w := newWorld(t)
	run := w.toRunning()
	in := w.endedFail(run, contract.FailureClassLimit, w.sig(), nil)
	before := mustJSON(t, in.Payload)
	res := w.accept(in)
	if after := mustJSON(t, res.in.Payload); !bytes.Equal(before, after) {
		t.Fatalf("reported payload mutated:\nbefore %s\nafter  %s", before, after)
	}
}

// TestK6SchemaDescribesNullSignature — AC-4: stage-run.v1 documents when failure_signature is null.
func TestK6SchemaDescribesNullSignature(t *testing.T) {
	d, ok := dig(schemaJSON(t, "stage-run.v1.json"), "properties", "failure_signature").(map[string]any)["description"].(string)
	if !ok || !strings.Contains(strings.ToLower(d), "reclassif") {
		t.Fatalf("stage-run.v1 properties.failure_signature.description = %q; want one mentioning reclassification", d)
	}
}
