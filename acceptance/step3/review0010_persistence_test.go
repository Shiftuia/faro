package step3_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

func TestPersistableResultBodies(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
		key  contract.StageOutcome
	}{
		{"only status", func(b map[string]any) { clear(b); b["status"] = "done" }, contract.StageOutcomeDone},
		{"unknown source kind", func(b map[string]any) { b["sources"].([]any)[0].(map[string]any)["kind"] = "future" }, contract.StageOutcomeDone},
		{"null required list", func(b map[string]any) { b["findings"] = nil }, contract.StageOutcomeDone},
		{"unknown member", func(b map[string]any) { b["extra"] = true }, contract.StageOutcomeDone},
		{"question on done", func(b map[string]any) { b["question"] = researchBody(true)["question"] }, contract.StageOutcomeDone},
		{"null question on blocked", func(b map[string]any) { b["question"] = nil }, contract.StageOutcomeBlocked},
		{"missing delivery target", func(b map[string]any) { delete(b, "target") }, contract.StageOutcomeDelivered},
		{"unknown delivery target", func(b map[string]any) { b["target"] = "future" }, contract.StageOutcomeDelivered},
		{"bad commit", func(b map[string]any) { b["commit"] = "a" }, contract.StageOutcomeDelivered},
		{"null delivery rejection", func(b map[string]any) { b["rejection"] = nil }, contract.StageOutcomeRejected},
		{"unknown delivery rejection", func(b map[string]any) { b["rejection"] = "future" }, contract.StageOutcomeRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			var run contract.UUID
			if tc.key == contract.StageOutcomeDone || tc.key == contract.StageOutcomeBlocked {
				run = w.toRunning()
			} else {
				_, run = w.toDeliverRunning()
			}
			in := w.endedOK(run, tc.key)
			p := in.Payload.(contract.EventPayloadStageRunEnded)
			tc.edit(p.Result.Body)
			res := w.accept(in)
			mustInvalidOutputPath(t, w, res, run)
			if w.run(run).ResultSchema != nil {
				t.Error("failed report retained a result schema")
			}
		})
	}
}

func expectValidEnvelope(t *testing.T, in task.Input) {
	t.Helper()
	if err := validateInputEnvelope(t, in); err != nil {
		t.Fatalf("test fixture does not fit event.v1: %v", err)
	}
}

func validateInputEnvelope(t *testing.T, in task.Input) error {
	t.Helper()
	event := in.Event
	if err := json.Unmarshal(mustJSON(t, in.Payload), &event.Payload); err != nil {
		t.Fatal(err)
	}
	return validate("faro/event.v1", event)
}

func TestMalformedStoredResultFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(contract.StageRunRecordResult)
	}{
		{"finding confidence", func(b contract.StageRunRecordResult) {
			b["findings"].([]any)[0].(map[string]any)["confidence"] = "future"
		}},
		{"source kind", func(b contract.StageRunRecordResult) { b["sources"].([]any)[0].(map[string]any)["kind"] = "future" }},
		{"question on done", func(b contract.StageRunRecordResult) { b["question"] = researchBody(true)["question"] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			w.accept(w.endedOK(run, contract.StageOutcomeDone))
			w.state = cloneState(t, w.state)
			tc.edit(*w.find(run).Result)
			if res := w.try(w.admitted(w.last(), true)); res.err == nil {
				t.Fatal("Apply accepted an aggregate with a malformed stored result")
			}
		})
	}
}

func terminalExample(t *testing.T) contract.EventPayloadStageRunEnded {
	t.Helper()
	e := decodeAs[contract.EventRecord](t, "faro/event.v1", exampleInstance(t, "event.stage-run-ended-succeeded.json"))
	return decodeAs[contract.EventPayloadStageRunEnded](t, "faro/event.v1#/$defs/payload/stage_run_ended", mustJSON(t, e.Payload))
}

func TestTerminalMetadataIsPersistable(t *testing.T) {
	const (
		succeeded = contract.TerminalStageRunStateSucceeded
		failed    = contract.TerminalStageRunStateFailed
		stopped   = contract.TerminalStageRunStateStopped
	)
	duplicate := func(p *contract.EventPayloadStageRunEnded) {
		repeatedNumber := deepCopy(p.Invocations[0])
		repeatedNumber.Stdout.Bytes++
		p.Invocations = append(p.Invocations, repeatedNumber)
	}
	reversed := func(p *contract.EventPayloadStageRunEnded) {
		p.Transcript.OffsetStart, p.Transcript.OffsetEnd = 2, 1
	}
	for _, tc := range []struct {
		name   string
		state  contract.TerminalStageRunState
		edit   func(*contract.EventPayloadStageRunEnded)
		bad    bool
		cancel bool
	}{
		{"two distinct invocations and range", succeeded, nil, false, false},
		{"preserve metadata on failed", failed, nil, false, false},
		{"preserve metadata on stopped", stopped, nil, false, true},
		{"zero-length range", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Transcript.OffsetEnd = p.Transcript.OffsetStart }, false, false},
		{"nullable metadata", succeeded, func(p *contract.EventPayloadStageRunEnded) {
			p.Transcript = nil
			inv := &p.Invocations[0]
			inv.EndedAt, inv.ExitCode, inv.SessionID, inv.ModelReported = nil, nil, nil, nil
			inv.Usage.ReasoningTokens, inv.Usage.CostUSD = nil, nil
		}, false, false},
		{"duplicate invocation number", succeeded, duplicate, true, false},
		{"nonpositive invocation number", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Invocations[0].N = 0 }, true, false},
		{"negative invocation usage", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Invocations[0].Usage.InputTokens = -1 }, true, false},
		{"reversed offsets", succeeded, reversed, true, false},
		{"reversed offsets on failed", failed, reversed, true, false},
		{"duplicate on stopped under cancel", stopped, duplicate, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			if tc.cancel {
				w.accept(w.cancelled())
			}
			var in task.Input
			switch tc.state {
			case succeeded:
				in = w.endedOK(run, contract.StageOutcomeDone)
			case failed:
				in = w.endedFail(run, contract.FailureClassTransient, w.sig(), nil)
			case stopped:
				in = w.endedStopped(run)
			}
			p := in.Payload.(contract.EventPayloadStageRunEnded)
			example := terminalExample(t)
			first := example.Invocations[0]
			second := deepCopy(first)
			second.N, second.Kind, second.Stdout.Bytes = first.N+1, contract.InvocationKindRepair, 17
			second.Usage.InputTokens, second.Usage.OutputTokens, second.Usage.CostUSD = 90, 29, ptr(contract.Decimal("0.02"))
			p.Invocations, p.Transcript = []contract.Invocation{first, second}, example.Transcript
			if tc.edit != nil {
				tc.edit(&p)
			}
			in.Payload = p
			if !tc.bad {
				expectValidEnvelope(t, in)
			}
			res := w.accept(in)
			closes(t, res.out, run, *in.Event.CausationID)
			if !tc.bad {
				if rec := w.run(run); rec.State != contract.StageRunState(tc.state) {
					t.Fatalf("run ended as %s, want %s", rec.State, tc.state)
				}
				return
			}
			rec := w.run(run)
			if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil ||
				*rec.FailureClass != contract.FailureClassProtocolError || rec.Result != nil || rec.ResultSchema != nil {
				t.Fatalf("malformed metadata must settle as failed(protocol_error) with no result, got %s", describe(in, res.out))
			}
			if len(derivedOf[contract.EventPayloadStageRunCreated](res.out)) != 0 {
				t.Fatal("protocol failure created a successor run")
			}
			if tc.cancel {
				w.mustTask(contract.TaskStateCancelled)
				noSuccessor(t, res.out)
				return
			}
			w.mustTask(contract.TaskStateBlocked)
			gate := w.openGate()
			if gate == nil || gate.Kind != contract.GateKindFailure || gate.Context.FailureClass == nil ||
				*gate.Context.FailureClass != contract.FailureClassProtocolError {
				t.Fatalf("wanted a protocol_error failure gate, got %+v", gate)
			}
		})
	}
}

func TestDecisionQuestionMustBePersistable(t *testing.T) {
	for _, tc := range []struct{ name, question string }{
		{"leading NUL", "\x00Proceed?"},
		{"embedded NUL", "Proceed?\x00 please"},
		{"trailing NUL", "Proceed?\x00"},
		{"line break", "Proceed?\nPlease choose."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			body := blockedBody(tc.question, "go", [2]string{"go", "Go"})
			res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body))
			if strings.ContainsRune(tc.question, 0) {
				mustInvalidOutputPath(t, w, res, run)
			} else if gate := w.openGate(); gate == nil || gate.Question != tc.question {
				t.Fatalf("wanted a decision gate preserving the question, got %+v", gate)
			}
		})
	}
}

func TestDeliveryOutcomeReferenceUsesCharacterBound(t *testing.T) {
	def := dig(schemaJSON(t, "common.v1.json"), "$defs", "outcome", "properties", "delivery_ref").(map[string]any)
	bound := int(def["anyOf"].([]any)[0].(map[string]any)["maxLength"].(float64))
	commit := deliveryBody("")["commit"].(string)
	one, two := strings.Repeat("д", 120), strings.Repeat("я", 120)
	prefix := one + "/" + two + "/"
	const pathLimit = 471
	maxPath := prefix + strings.Repeat("文", pathLimit-utf8.RuneCountInString(prefix))
	if utf8.RuneCountInString(maxPath+"@"+commit) != bound {
		t.Fatal("fixture does not hit the outcome schema boundary")
	}
	for _, tc := range []struct {
		name        string
		ref, commit any
		want        *string
	}{
		{"within bound", one + "/" + two, commit, ptr(one + "/" + two + "@" + commit)},
		{"exact bound", maxPath, commit, ptr(maxPath + "@" + commit)},
		{"null path", nil, commit, nil},
		{"null commit", one, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			_, run := w.toDeliverRunning()
			body := deliveryBody("")
			body["ref"], body["commit"] = tc.ref, tc.commit
			if err := validate("faro/delivery.v1", body); err != nil {
				t.Fatalf("delivery fixture: %v", err)
			}
			res := w.accept(w.endedWith(run, contract.OutputContractFaroDeliveryV1, contract.StageOutcomeDelivered, body))
			w.mustTask(contract.TaskStateDone)
			want := &contract.Outcome{Code: contract.OutcomeCodeDelivered, DeliveryRef: tc.want}
			changes := derivedOf[contract.EventPayloadTaskStateChanged](res.out)
			if len(changes) != 1 || !jsonEqual(t, changes[0].Outcome, want) || !jsonEqual(t, w.task().Outcome, want) {
				t.Fatalf("task and derived outcomes must both contain %s, got task %s and changes %s",
					mustJSON(t, want), mustJSON(t, w.task().Outcome), mustJSON(t, changes))
			}
		})
	}
	for _, tc := range []struct {
		name   string
		commit any
	}{
		{"over bound", commit},
		{"over bound with null commit", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			_, run := w.toDeliverRunning()
			body := deliveryBody("")
			body["ref"], body["commit"] = maxPath+"z", tc.commit
			if err := validate("faro/delivery.v1", body); err == nil {
				t.Error("delivery.v1 accepted a 472-character path")
			}
			in := w.endedWith(run, contract.OutputContractFaroDeliveryV1, contract.StageOutcomeDelivered, body)
			expectValidEnvelope(t, in)
			res := w.accept(in)
			mustInvalidOutputPath(t, w, res, run)
			if w.task().Outcome != nil {
				t.Errorf("invalid delivery recorded a task outcome: %+v", w.task().Outcome)
			}
			for _, change := range derivedOf[contract.EventPayloadTaskStateChanged](res.out) {
				if change.Outcome != nil {
					t.Errorf("invalid delivery emitted a task outcome: %+v", change.Outcome)
				}
			}
		})
	}
}
