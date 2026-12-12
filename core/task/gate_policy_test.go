package task

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// withDecisionPolicy stands a regenerated decision row of gate.v1 x-faro-gate-kinds in for the shipped one: the
// table core reads through gateKindTable and the envelope validator's reserved and auto-default ids, which
// contractgen derives from the same row (TestReservedIDsFollowTheDecisionPolicy there).
func withDecisionPolicy(t *testing.T, decision contract.GateKindSpec, reserved, autoDefault []string) {
	t.Helper()
	table, oldReserved, oldAuto := gateKindTable, envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs
	t.Cleanup(func() {
		gateKindTable, envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs = table, oldReserved, oldAuto
	})
	gateKindTable = func(kind contract.GateKind) (contract.GateKindSpec, bool) {
		if kind == contract.GateKindDecision {
			return decision, true
		}
		return table(kind)
	}
	envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs = reserved, autoDefault
}

func blockedQuestion(def string, options ...[2]string) contract.EventPayloadStageRunEndedResultBody {
	opts := make([]any, 0, len(options))
	for _, o := range options {
		opts = append(opts, map[string]any{"id": o[0], "label": o[1]})
	}
	return contract.EventPayloadStageRunEndedResultBody{
		"status":   "blocked",
		"question": map[string]any{"text": "Continue the research?", "options": opts, "default_option": def},
	}
}

func optionEffects(opts []contract.Option) map[contract.Key]contract.GateEffect {
	out := map[contract.Key]contract.GateEffect{}
	for _, o := range opts {
		out[o.ID] = o.Effect
	}
	return out
}

// blockedDecisionGate drives a task through Apply to its blocked run and returns the state holding the decision gate
// the agent's question opened.
func blockedDecisionGate(t *testing.T, env Env, question map[string]any) (State, *seqIDs, contract.GateRecord) {
	t.Helper()
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000002")
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	apply := func(s State, seq contract.Seq, ts contract.Timestamp, kind contract.EventKind, runID *contract.UUID, actor contract.Actor, payload any) Output {
		t.Helper()
		out, err := Apply(s, Input{Event: contract.EventRecord{
			Schema: "faro.event.v1", ID: ids.Next(), Seq: seq, Ts: ts, Kind: kind, TaskID: &taskID, StageRunID: runID, Actor: actor,
		}, Payload: payload}, env, ids)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return out
	}
	out := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil,
		contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}, contract.EventPayloadTaskSubmitted{
			Spec: contract.TaskSpec{Schema: "faro.task-spec.v1", Title: "t", BriefMD: "b", PriorityClass: contract.PriorityClassP2,
				Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k"},
			WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: contract.SHA256(strings.Repeat("b", 64))},
			SubmitSHA256: contract.SHA256(strings.Repeat("c", 64)),
		})
	out = apply(out.State, 2, "2026-11-26T10:00:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	run := out.State.Runs[0].Record.ID
	route := &contract.Route{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh,
		AccountID: "primary-account", Source: contract.RouteSourceRoutingTable}
	out = apply(out.State, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &run, sys, contract.EventPayloadStageRunAdmitted{Route: route})
	out = apply(out.State, 4, "2026-11-26T10:01:00Z", contract.EventKindStageRunEnded, &run, sys, contract.EventPayloadStageRunEnded{
		State: contract.TerminalStageRunStateSucceeded, Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{Schema: testResult, RoutingKey: contract.StageOutcomeBlocked,
			Body: contract.EventPayloadStageRunEndedResultBody{
				"status": "blocked", "title": "t", "summary": "s", "document_md": "# d", "sources": []any{},
				"findings": []any{}, "open_questions": []any{}, "question": question,
			}},
	})
	return out.State, ids, out.State.Gates[0]
}

// A decision row with agent_default false makes core offer the table's fixed options and default in place of the
// agent's, even when the agent names a different default of its own, and that stopping default applies by itself
// at the gate's deadline and not before (INV-15).
func TestDecisionUsesRegeneratedFixedPolicy(t *testing.T) {
	stop := contract.GateKindOptionSpec{ID: "cancel", Label: "Stop this task", Effect: contract.GateEffectCancel}
	withDecisionPolicy(t, contract.GateKindSpec{
		Kind: contract.GateKindDecision, DefaultOption: "cancel", FixedOptions: []contract.GateKindOptionSpec{stop},
	}, []string{"cancel"}, []string{"cancel"})

	state, ids, gate := blockedDecisionGate(t, testEnv(t, true), map[string]any{
		"text": "Continue the research?", "default_option": "go", "options": []any{map[string]any{"id": "go", "label": "Go"}},
	})
	want := []contract.Option{{ID: stop.ID, Label: stop.Label, Effect: stop.Effect}}
	const deadline = "2026-11-26T11:01:00.000000000Z"
	if gate.DefaultOption != "cancel" || !slices.Equal(gate.Options, want) || gate.Deadline == nil || *gate.Deadline != deadline {
		t.Fatalf("fixed decision policy: gate %+v; want the table's options %+v, default cancel and deadline %s", gate, want, deadline)
	}
	answer := func(seq contract.Seq, ts contract.Timestamp) Output {
		t.Helper()
		taskID := state.Task.Record.ID
		out, err := Apply(state, Input{Event: contract.EventRecord{
			Schema: "faro.event.v1", ID: ids.Next(), Seq: seq, Ts: ts, Kind: contract.EventKindGateAnswered, TaskID: &taskID,
			Actor: contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"},
		}, Payload: contract.EventPayloadGateAnswered{GateID: gate.ID, Option: "cancel"}}, testEnv(t, true), ids)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if early := answer(5, "2026-11-26T11:00:59.999999999Z"); len(early.Derived) != 1 || early.Derived[0].Event.Kind != contract.EventKindEventRejected {
		t.Errorf("the stopping default applied before its deadline: %+v", early.Derived)
	}
	if at := answer(6, "2026-11-26T11:01:00Z"); at.State.Task.Record.State != contract.TaskStateCancelled {
		t.Errorf("task state at the deadline = %s, want cancelled", at.State.Task.Record.State)
	}
}

// Renaming the decision's one fixed option in gate.v1 moves core's reserved id with it: the new id is refused as
// an agent option, and the old one becomes an ordinary agent option that resumes.
func TestResearchReservedIDsFollowRegeneratedPolicy(t *testing.T) {
	const reserved = "stop-research"
	withDecisionPolicy(t, contract.GateKindSpec{
		Kind: contract.GateKindDecision, AgentDefault: true, AgentOptionEffect: contract.GateEffectResume,
		FixedOptions: []contract.GateKindOptionSpec{{ID: reserved, Label: "Cancel", Effect: contract.GateEffectCancel}},
	}, []string{reserved}, []string{})

	_, opts, def, ok := parseEnvelopeQuestion(blockedQuestion("go", [2]string{"go", "Go"}, [2]string{"cancel", "Alternative"}), true)
	effects := optionEffects(opts)
	if !ok || def != "go" || effects["cancel"] != contract.GateEffectResume || effects[reserved] != contract.GateEffectCancel {
		t.Fatalf("the old fixed id must be an agent option beside the renamed fixed one: ok %v, options %+v", ok, opts)
	}
	if _, _, _, ok := parseEnvelopeQuestion(blockedQuestion("go", [2]string{"go", "Go"}, [2]string{reserved, "Alternative"}), true); ok {
		t.Errorf("an agent option named the renamed reserved id %q and core accepted it", reserved)
	}
}
