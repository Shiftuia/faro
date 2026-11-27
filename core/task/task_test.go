package task

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

type seqIDs struct{ n int }

func (s *seqIDs) Next() contract.UUID {
	s.n++
	hex := strconv.FormatInt(int64(s.n), 16)
	pad := strings.Repeat("0", 12-len(hex)) + hex
	return contract.UUID("0193a1b2-0001-7000-8000-" + pad)
}

func testGraph(t *testing.T, autoDefault bool) *graph.Graph {
	t.Helper()
	role := contract.Key("dev")
	deliverTarget := contract.DeliverTargetVault
	dir := contract.WorkspaceKindDir
	execStage := contract.Key("execute")
	delStage := contract.Key("deliver")
	decGate := contract.GateKindDecision
	failGate := contract.GateKindFailure
	delivered := contract.OutcomeCodeDelivered

	decl := contract.WorkType{
		Schema:              "faro.work-type.v1",
		Name:                "research",
		Version:             1,
		Summary:             "test research",
		DecisionAutoDefault: autoDefault,
		GateKinds:           []contract.GateKind{contract.GateKindDecision, contract.GateKindFailure},
		Workspace:           contract.WorkTypeWorkspace{Zero: &dir},
		Entry:               execStage,
		TerminalOutcomes:    []contract.OutcomeCode{delivered},
		Stages: []contract.WorkTypeStage{
			{
				ID:              execStage,
				Kind:            contract.StageKindExecute,
				Permissions:     []contract.Permission{contract.PermissionRo},
				Role:            &role,
				RoleOverride:    true,
				ResourceProfile: contract.ResourceClassAgent,
				OutputContract:  contract.OutputContractFaroResultResearchV1,
			},
			{
				ID:              delStage,
				Kind:            contract.StageKindDeliver,
				ResourceProfile: contract.ResourceClassLight,
				OutputContract:  contract.OutputContractFaroDeliveryV1,
				Params:          contract.WorkTypeStageParams{DeliverTarget: &deliverTarget},
			},
		},
		Edges: []contract.Edge{
			{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &delStage}},
			{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
			{From: delStage, On: contract.StageOutcomeDelivered, To: contract.EdgeTo{End: &delivered}},
			{From: delStage, On: contract.StageOutcomeRejected, To: contract.EdgeTo{Gate: &failGate}},
		},
	}
	g, err := graph.New(decl)
	if err != nil {
		t.Fatalf("graph.New: %v", err)
	}
	return g
}

func testEnv(t *testing.T, autoDefault bool) Env {
	t.Helper()
	return Env{
		Graph: testGraph(t, autoDefault),
		Config: contract.Config{
			Gates: contract.ConfigGates{DeadlineS: contract.ConfigGatesDeadlineS{Decision: 3600, Failure: 86400}},
			Limits: contract.ConfigLimits{
				StopGraceS:  30,
				StallS:      300,
				ExitGraceS:  10,
				ResumeMinS:  60,
				WallBudgetS: contract.ConfigLimitsWallBudgetS{S: 600, M: 1800, L: 3600},
			},
			Retry: contract.ConfigRetry{
				ResumeAttempts:    2,
				TransientBackoffS: []int{60, 300},
			},
		},
		AgentSkillsCommit: contract.GitSHA(strings.Repeat("a", 40)),
	}
}

func TestExtendBudgetFlowsThroughGateAnswerToResumedRun(t *testing.T) {
	env := testEnv(t, false)
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000001")
	dima := contract.Actor{Kind: contract.ActorKindDima, ID: "dima"}
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}

	apply := func(s State, seq contract.Seq, ts contract.Timestamp, kind contract.EventKind, runID *contract.UUID, actor contract.Actor, payload any) Output {
		t.Helper()
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema:     "faro.event.v1",
				ID:         ids.Next(),
				Seq:        seq,
				Ts:         ts,
				Kind:       kind,
				TaskID:     &taskID,
				StageRunID: runID,
				Actor:      actor,
			},
			Payload: payload,
		}, env, ids)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return out
	}

	out := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, dima, contract.EventPayloadTaskSubmitted{
		Spec: contract.TaskSpec{
			Schema:         "faro.task-spec.v1",
			Title:          "t",
			BriefMD:        "b",
			PriorityClass:  contract.PriorityClassP2,
			Tier:           contract.TierM,
			WorkType:       "research",
			IdempotencyKey: "k1",
		},
		WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: contract.SHA256(strings.Repeat("b", 64))},
		SubmitSHA256: contract.SHA256(strings.Repeat("c", 64)),
	})
	out = apply(out.State, 2, "2026-11-26T10:00:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	r1 := out.State.Runs[0].Record.ID
	execRoute := &contract.Route{
		CLI:       contract.CLIClaude,
		Model:     "claude-opus-5-5",
		Effort:    contract.EffortHigh,
		AccountID: "claude-max",
		Source:    contract.RouteSourceRoutingTable,
	}
	out = apply(out.State, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &r1, sys, contract.EventPayloadStageRunAdmitted{Route: execRoute})
	out = apply(out.State, 4, "2026-11-26T10:01:00Z", contract.EventKindStageRunEnded, &r1, sys, contract.EventPayloadStageRunEnded{
		State:       contract.TerminalStageRunStateFailed,
		Invocations: []contract.Invocation{},
		Failure: &contract.EventPayloadStageRunEndedFailure{
			Class:     contract.FailureClassBudgetExhausted,
			Signature: contract.SHA256(strings.Repeat("d", 64)),
		},
	})
	gateID := out.State.Gates[0].ID
	ext := 1800
	reason := contract.ReasonText("more time")
	out = apply(out.State, 5, "2026-11-26T10:02:00Z", contract.EventKindGateAnswered, nil, dima, contract.EventPayloadGateAnswered{
		GateID:        gateID,
		Option:        "extend_budget",
		Reason:        &reason,
		ExtendBudgetS: &ext,
	})
	if ans := out.State.Gates[0].Answer; ans == nil || ans.ExtendBudgetS == nil || *ans.ExtendBudgetS != 1800 {
		t.Fatalf("gate.Answer.ExtendBudgetS = %+v, want 1800", ans)
	}
	out = apply(out.State, 6, "2026-11-26T10:02:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	var found bool
	for _, d := range out.Derived {
		if p, ok := d.Payload.(contract.EventPayloadStageRunCreated); ok {
			found = true
			if p.Inputs.ExtendBudgetS == nil || *p.Inputs.ExtendBudgetS != 1800 {
				t.Fatalf("stage_run.created inputs.extend_budget_s = %v, want 1800", p.Inputs.ExtendBudgetS)
			}
		}
	}
	if !found {
		t.Fatal("missing stage_run.created")
	}
}

func TestDecisionAutoDefaultSetsDeadlineOnlyForCancelDefault(t *testing.T) {
	env := testEnv(t, true)
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000002")
	dima := contract.Actor{Kind: contract.ActorKindDima, ID: "dima"}
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}

	apply := func(s State, seq contract.Seq, ts contract.Timestamp, kind contract.EventKind, runID *contract.UUID, actor contract.Actor, payload any) Output {
		t.Helper()
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema:     "faro.event.v1",
				ID:         ids.Next(),
				Seq:        seq,
				Ts:         ts,
				Kind:       kind,
				TaskID:     &taskID,
				StageRunID: runID,
				Actor:      actor,
			},
			Payload: payload,
		}, env, ids)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return out
	}

	out := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, dima, contract.EventPayloadTaskSubmitted{
		Spec: contract.TaskSpec{
			Schema:         "faro.task-spec.v1",
			Title:          "t",
			BriefMD:        "b",
			PriorityClass:  contract.PriorityClassP2,
			Tier:           contract.TierM,
			WorkType:       "research",
			IdempotencyKey: "k2",
		},
		WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: contract.SHA256(strings.Repeat("b", 64))},
		SubmitSHA256: contract.SHA256(strings.Repeat("c", 64)),
	})
	out = apply(out.State, 2, "2026-11-26T10:00:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	r1 := out.State.Runs[0].Record.ID
	execRoute := &contract.Route{
		CLI:       contract.CLIClaude,
		Model:     "claude-opus-5-5",
		Effort:    contract.EffortHigh,
		AccountID: "claude-max",
		Source:    contract.RouteSourceRoutingTable,
	}
	out = apply(out.State, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &r1, sys, contract.EventPayloadStageRunAdmitted{Route: execRoute})
	out = apply(out.State, 4, "2026-11-26T10:01:00Z", contract.EventKindStageRunEnded, &r1, sys, contract.EventPayloadStageRunEnded{
		State:       contract.TerminalStageRunStateSucceeded,
		Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{
			Schema:     contract.OutputContractFaroResultResearchV1,
			RoutingKey: contract.StageOutcomeBlocked,
			Body: contract.EventPayloadStageRunEndedResultBody{
				"status":         "blocked",
				"title":          "t",
				"summary":        "s",
				"document_md":    "# d",
				"sources":        []any{},
				"findings":       []any{},
				"open_questions": []any{},
				"question": map[string]any{
					"text":           "Proceed?",
					"default_option": "go",
					"options":        []any{map[string]any{"id": "go", "label": "Go"}},
				},
			},
		},
	})
	g := out.State.Gates[0]
	if g.Kind != contract.GateKindDecision || g.DefaultOption != "go" || g.Deadline != nil {
		t.Fatalf("decision gate = %+v, want untimed decision gate with agent default go", g)
	}
}

func TestStageRunEndedValidatesPayloadEnumsBeforeRejections(t *testing.T) {
	env := testEnv(t, false)
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000003")
	runID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000004")
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}

	out, err := Apply(State{}, Input{
		Event: contract.EventRecord{
			Schema:     "faro.event.v1",
			ID:         ids.Next(),
			Seq:        1,
			Ts:         "2026-11-26T10:00:00Z",
			Kind:       contract.EventKindStageRunEnded,
			TaskID:     &taskID,
			StageRunID: &runID,
			Actor:      sys,
		},
		Payload: contract.EventPayloadStageRunEnded{
			State:       contract.TerminalStageRunState("bogus"),
			Invocations: []contract.Invocation{},
		},
	}, env, ids)
	if err == nil {
		t.Fatalf("expected error on unknown terminal state with absent task, got output %+v", out)
	}
}
