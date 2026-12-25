package task

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

func humanGraph(t *testing.T) *graph.Graph {
	t.Helper()
	act := contract.Key("act")
	done := contract.OutcomeCode("done")
	decl := contract.WorkType{
		Schema:           "faro.work-type.v2",
		Name:             "owner.action",
		Version:          1,
		Summary:          "owner action",
		Intake:           contract.WorkTypeIntake{Repos: []contract.RepoCount{contract.RepoCountZero}, Aliases: []contract.WorkTypeIntakeAliasesElem{}},
		GateKinds:        []contract.GateKind{contract.GateKindAction},
		Entry:            act,
		TerminalOutcomes: []contract.OutcomeCode{done},
		Stages: []contract.WorkTypeStage{
			{ID: act, Kind: contract.StageKindHuman, InputFrom: []contract.Key{}, Human: &contract.StageHuman{Gate: contract.GateKindAction}},
		},
		Edges: []contract.Edge{
			{From: act, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
		},
	}
	g, err := graph.New(decl, nil)
	if err != nil {
		t.Fatalf("graph.New(human): %v", err)
	}
	return g
}

func humanEnv(t *testing.T) Env {
	t.Helper()
	env := testEnv(t, false)
	env.Graph = humanGraph(t)
	env.Config.Gates.AllowedActors = contract.ConfigGatesAllowedActors{
		Decision: []contract.ActorName{"owner"},
		Failure:  []contract.ActorName{"ops-only"},
	}
	return env
}

func submitHuman(t *testing.T, env Env, brief string, release *bool) (Output, contract.UUID) {
	t.Helper()
	taskID := contract.UUID("0193a1b2-1000-7000-8000-000000000001")
	in := Input{
		Event: contract.EventRecord{
			Schema: "faro.event.v1",
			ID:     "0193a1b2-1000-7000-8000-000000000010",
			Seq:    10,
			Ts:     "2026-12-25T10:00:00.000000000Z",
			Kind:   contract.EventKindTaskSubmitted,
			TaskID: &taskID,
			Actor:  contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"},
		},
		Payload: contract.EventPayloadTaskSubmitted{
			Spec: contract.TaskSpec{
				Schema:         "faro.task-spec.v1",
				IdempotencyKey: "k-human-1",
				Title:          "Enable Sheets API",
				BriefMD:        brief,
				WorkType:       "owner.action",
				Acceptance:     []contract.AcceptanceItem{},
				Repos:          []contract.TaskRepo{},
				PriorityClass:  contract.PriorityClassP2,
				Tier:           contract.TierS,
				Release:        release,
			},
			WorkType:     contract.WorkTypeRef{Name: "owner.action", Version: 1, SHA256: contract.SHA256(strings.Repeat("a", 64))},
			SubmitSHA256: contract.SHA256(strings.Repeat("b", 64)),
		},
	}
	out, err := Apply(State{}, in, env, &seqIDs{})
	if err != nil {
		t.Fatalf("Apply(submit): %v", err)
	}
	return out, taskID
}

func gateAnswerInput(seq contract.Seq, ts contract.Timestamp, taskID, gateID contract.UUID, actor string, opt contract.Key, reason *contract.ReasonText, ext *int) Input {
	idHex := "0193a1b2-1000-7000-8000-0000000000" + string(rune('a'+seq%26)) + string(rune('0'+seq%10))
	return Input{
		Event: contract.EventRecord{
			Schema: "faro.event.v1",
			ID:     contract.UUID(idHex),
			Seq:    seq,
			Ts:     ts,
			Kind:   contract.EventKindGateAnswered,
			TaskID: &taskID,
			Actor:  contract.Actor{Kind: contract.ActorKindHuman, ID: actor},
		},
		Payload: contract.EventPayloadGateAnswered{
			GateID:        gateID,
			Option:        opt,
			Reason:        reason,
			ExtendBudgetS: ext,
		},
	}
}

func assertActionGateOpened(t *testing.T, out Output, wantQuestion string) contract.GateRecord {
	t.Helper()
	if out.State.Task == nil || out.State.Task.Record.State != contract.TaskStateBlocked {
		t.Fatalf("task state = %+v, want blocked", out.State.Task)
	}
	if out.State.Task.Record.CurrentStage == nil || *out.State.Task.Record.CurrentStage != "act" {
		t.Fatalf("current_stage = %v, want act", out.State.Task.Record.CurrentStage)
	}
	if len(out.State.Runs) != 0 || len(out.Commands) != 0 {
		t.Fatalf("runs=%d commands=%d, want 0 and 0", len(out.State.Runs), len(out.Commands))
	}
	if len(out.State.Gates) != 1 {
		t.Fatalf("gates = %d, want 1", len(out.State.Gates))
	}
	g := out.State.Gates[0]
	if g.Kind != contract.GateKindAction || g.State != contract.GateStateOpen || g.StageRunID != nil || g.Deadline != nil {
		t.Fatalf("gate = %+v, want open action gate with no run and no deadline", g)
	}
	if g.Context.Source != contract.ContextSourceHumanStage {
		t.Fatalf("context.source = %q, want human_stage", g.Context.Source)
	}
	if g.DefaultOption != "cancel" || g.Question != wantQuestion {
		t.Fatalf("default=%q question=%q", g.DefaultOption, g.Question)
	}
	if len(g.AllowedActors) != 1 || g.AllowedActors[0] != "owner" {
		t.Fatalf("allowed_actors = %v, want [owner]", g.AllowedActors)
	}
	wantOpts := []contract.Key{"done", "discuss", "cancel"}
	if len(g.Options) != len(wantOpts) {
		t.Fatalf("options = %+v, want %v", g.Options, wantOpts)
	}
	for i, id := range wantOpts {
		if g.Options[i].ID != id {
			t.Fatalf("option[%d] = %q, want %q", i, g.Options[i].ID, id)
		}
	}
	if len(out.Derived) != 3 ||
		out.Derived[0].Event.Kind != contract.EventKindTaskStateChanged ||
		out.Derived[1].Event.Kind != contract.EventKindGateOpened ||
		out.Derived[2].Event.Kind != contract.EventKindTaskStateChanged {
		t.Fatalf("derived = %+v, want [state_changed(queued), gate.opened, state_changed(blocked)]", out.Derived)
	}
	return g
}

func TestHumanStageSubmitAndReleaseOpenActionGate(t *testing.T) {
	env := humanEnv(t)

	t.Run("submit opens action gate at once", func(t *testing.T) {
		out, _ := submitHuman(t, env, "Enable the API in GCP console.", nil)
		assertActionGateOpened(t, out, "Enable the API in GCP console.")
	})

	t.Run("long multibyte brief is clipped on a rune boundary", func(t *testing.T) {
		longBrief := strings.Repeat("я", 4500)
		out, _ := submitHuman(t, env, longBrief, nil)
		if len(out.State.Gates) != 1 {
			t.Fatalf("gates = %d, want 1", len(out.State.Gates))
		}
		q := out.State.Gates[0].Question
		if !utf8.ValidString(q) || utf8.RuneCountInString(q) != 4000 {
			t.Fatalf("question runes=%d valid=%v, want 4000 valid UTF-8", utf8.RuneCountInString(q), utf8.ValidString(q))
		}
	})

	t.Run("held task stays in backlog until released", func(t *testing.T) {
		held := false
		out, taskID := submitHuman(t, env, "Decide pricing tier.", &held)
		if out.State.Task.Record.State != contract.TaskStateBacklog || len(out.State.Gates) != 0 || len(out.State.Runs) != 0 {
			t.Fatalf("held submit: state=%s gates=%d runs=%d", out.State.Task.Record.State, len(out.State.Gates), len(out.State.Runs))
		}
		rel := Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1",
				ID:     "0193a1b2-1000-7000-8000-000000000011",
				Seq:    11,
				Ts:     "2026-12-25T10:05:00.000000000Z",
				Kind:   contract.EventKindTaskReleased,
				TaskID: &taskID,
				Actor:  contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"},
			},
			Payload: contract.EventPayloadTaskReleased{
				WorkType: contract.WorkTypeRef{Name: "owner.action", Version: 1, SHA256: contract.SHA256(strings.Repeat("a", 64))},
			},
		}
		released, err := Apply(out.State, rel, env, &seqIDs{n: 50})
		if err != nil {
			t.Fatalf("Apply(release): %v", err)
		}
		assertActionGateOpened(t, released, "Decide pricing tier.")
	})
}

func TestActionGateAnswers(t *testing.T) {
	env := humanEnv(t)
	openOut, taskID := submitHuman(t, env, "Connect Facebook page.", nil)
	gate := assertActionGateOpened(t, openOut, "Connect Facebook page.")

	t.Run("done closes gate resolved and ends task done", func(t *testing.T) {
		in := gateAnswerInput(20, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "owner", "done", nil, nil)
		out, err := Apply(openOut.State, in, env, &seqIDs{n: 100})
		if err != nil {
			t.Fatalf("Apply(done): %v", err)
		}
		if out.State.Task.Record.State != contract.TaskStateDone ||
			out.State.Task.Record.Outcome == nil || out.State.Task.Record.Outcome.Code != "done" {
			t.Fatalf("task after done = %+v", out.State.Task.Record)
		}
		if out.State.Gates[0].State != contract.GateStateResolved || len(out.State.Runs) != 0 || len(out.Commands) != 0 {
			t.Fatalf("gate=%s runs=%d cmds=%d", out.State.Gates[0].State, len(out.State.Runs), len(out.Commands))
		}
	})

	t.Run("discuss twice appends notes and keeps same gate open then done closes", func(t *testing.T) {
		st := openOut.State
		for i, txt := range []string{"Need OAuth app review first", "App review approved"} {
			reason := contract.ReasonText(txt)
			ts := contract.Timestamp("2026-12-25T10:1" + string(rune('1'+i)) + ":00.000000000Z")
			in := gateAnswerInput(contract.Seq(21+i), ts, taskID, gate.ID, "owner", "discuss", &reason, nil)
			out, err := Apply(st, in, env, &seqIDs{n: 200 + i*10})
			if err != nil {
				t.Fatalf("Apply(discuss %d): %v", i, err)
			}
			if len(out.Derived) != 0 || len(out.Commands) != 0 {
				t.Fatalf("discuss %d emitted derived=%d commands=%d, want 0 and 0", i, len(out.Derived), len(out.Commands))
			}
			if out.State.Task.Record.State != contract.TaskStateBlocked || out.State.Task.Record.UpdatedAt != ts {
				t.Fatalf("task state=%s updated_at=%s", out.State.Task.Record.State, out.State.Task.Record.UpdatedAt)
			}
			g := out.State.Gates[0]
			if g.ID != gate.ID || g.State != contract.GateStateOpen || g.Answer != nil || g.ClosedAt != nil {
				t.Fatalf("gate changed unexpectedly: %+v", g)
			}
			if len(g.Notes) != i+1 || string(g.Notes[i].Reason) != txt || g.Notes[i].EventID != in.Event.ID {
				t.Fatalf("notes = %+v, want note %d %q", g.Notes, i, txt)
			}
			st = out.State
		}
		doneIn := gateAnswerInput(25, "2026-12-25T10:20:00.000000000Z", taskID, gate.ID, "owner", "done", nil, nil)
		final, err := Apply(st, doneIn, env, &seqIDs{n: 300})
		if err != nil {
			t.Fatalf("Apply(done after discuss): %v", err)
		}
		if final.State.Task.Record.State != contract.TaskStateDone || len(final.State.Gates[0].Notes) != 2 {
			t.Fatalf("final state=%s notes=%d", final.State.Task.Record.State, len(final.State.Gates[0].Notes))
		}
	})

	t.Run("cancel answer ends task cancelled", func(t *testing.T) {
		in := gateAnswerInput(30, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "owner", "cancel", nil, nil)
		out, err := Apply(openOut.State, in, env, &seqIDs{n: 400})
		if err != nil {
			t.Fatalf("Apply(cancel): %v", err)
		}
		if out.State.Task.Record.State != contract.TaskStateCancelled || out.State.Gates[0].State != contract.GateStateResolved {
			t.Fatalf("task=%s gate=%s", out.State.Task.Record.State, out.State.Gates[0].State)
		}
	})

	t.Run("task.cancelled closes open action gate cancelled", func(t *testing.T) {
		in := Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1",
				ID:     "0193a1b2-1000-7000-8000-000000000099",
				Seq:    31,
				Ts:     "2026-12-25T10:10:00.000000000Z",
				Kind:   contract.EventKindTaskCancelled,
				TaskID: &taskID,
				Actor:  contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"},
			},
			Payload: contract.EventPayloadTaskCancelled{Reason: "no longer needed"},
		}
		out, err := Apply(openOut.State, in, env, &seqIDs{n: 450})
		if err != nil {
			t.Fatalf("Apply(task.cancelled): %v", err)
		}
		if out.State.Task.Record.State != contract.TaskStateCancelled || out.State.Gates[0].State != contract.GateStateCancelled {
			t.Fatalf("task=%s gate=%s", out.State.Task.Record.State, out.State.Gates[0].State)
		}
	})

	t.Run("refusals keep gate open", func(t *testing.T) {
		blank := contract.ReasonText("  \t\n ")
		note := contract.ReasonText("valid")
		ext := 120
		for _, tc := range []struct {
			name string
			in   Input
			code contract.RejectReason
		}{
			{"discuss without reason", gateAnswerInput(40, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "owner", "discuss", nil, nil), contract.RejectReasonSchemaInvalid},
			{"discuss with blank reason", gateAnswerInput(41, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "owner", "discuss", &blank, nil), contract.RejectReasonSchemaInvalid},
			{"wrong actor (failure-only actor)", gateAnswerInput(42, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "ops-only", "discuss", &note, nil), contract.RejectReasonNotAllowedActor},
			{"done with extend_budget_s", gateAnswerInput(43, "2026-12-25T10:10:00.000000000Z", taskID, gate.ID, "owner", "done", nil, &ext), contract.RejectReasonSchemaInvalid},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, err := Apply(openOut.State, tc.in, env, &seqIDs{n: 500})
				if err != nil {
					t.Fatalf("Apply(%s): %v", tc.name, err)
				}
				if len(out.Derived) != 1 || out.Derived[0].Event.Kind != contract.EventKindEventRejected {
					t.Fatalf("derived = %+v, want event.rejected", out.Derived)
				}
				rej := out.Derived[0].Payload.(contract.EventPayloadEventRejected)
				if rej.ReasonCode != tc.code {
					t.Fatalf("reject code = %q, want %q", rej.ReasonCode, tc.code)
				}
				if out.State.Gates[0].State != contract.GateStateOpen || len(out.State.Gates[0].Notes) != 0 {
					t.Fatalf("gate mutated on refusal: %+v", out.State.Gates[0])
				}
			})
		}
	})
}
