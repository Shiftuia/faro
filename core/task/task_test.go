package task

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

type seqIDs struct{ n int }

// testResult is the result schema of the test graph's execute stage: core reads only its id, routing keys and
// whether it carries the envelope question.
const testResult = contract.OutputContract("faro/result.test.v1")

func (s *seqIDs) Next() contract.UUID {
	s.n++
	hex := strconv.FormatInt(int64(s.n), 16)
	pad := strings.Repeat("0", 12-len(hex)) + hex
	return contract.UUID("0193a1b2-0001-7000-8000-" + pad)
}

func testGraph(t *testing.T, autoDefault bool) *graph.Graph {
	t.Helper()
	role := contract.Key("dev")
	deliverTarget, deliverRepo := contract.Key("vault"), contract.Key("second-brain")
	dir := contract.WorkspaceKindDir
	execStage := contract.Key("execute")
	delStage := contract.Key("deliver")
	decGate := contract.GateKindDecision
	failGate := contract.GateKindFailure
	delivered := contract.OutcomeCodeDelivered

	decl := contract.WorkType{
		Schema:              "faro.work-type.v2",
		Name:                "research",
		Version:             1,
		Summary:             "test research",
		DecisionAutoDefault: autoDefault,
		Intake:              contract.WorkTypeIntake{Repos: []contract.RepoCount{contract.RepoCountZero}, Aliases: []contract.WorkTypeIntakeAliasesElem{}},
		GateKinds:           []contract.GateKind{contract.GateKindDecision, contract.GateKindFailure},
		Entry:               execStage,
		TerminalOutcomes:    []contract.OutcomeCode{delivered},
		Stages: []contract.WorkTypeStage{
			{
				ID: execStage, Kind: contract.StageKindExecute, Capacity: "agent", InputFrom: []contract.Key{},
				Agent: &contract.StageAgent{
					Role: role, RoleOverride: true, Permissions: []contract.Permission{contract.PermissionRo},
					Workspace: contract.StageAgentWorkspace{Zero: &dir}, Image: "agent",
					ResultSchema: testResult, Guidance: "Test the stage.", Params: contract.StageAgentParams{},
				},
			},
			{
				ID: delStage, Kind: contract.StageKindDeliver, Capacity: "light",
				RepoLease: &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &deliverRepo},
				InputFrom: []contract.Key{execStage},
				Deliver:   &contract.StageDeliver{Target: deliverTarget, Params: contract.StageDeliverParams{}},
			},
		},
		Edges: []contract.Edge{
			{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &delStage}},
			{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
			{From: delStage, On: contract.StageOutcomeDelivered, To: contract.EdgeTo{End: &delivered}},
			{From: delStage, On: contract.StageOutcomeRejected, To: contract.EdgeTo{Gate: &failGate}},
		},
	}
	g, err := graph.New(decl, []graph.Result{{
		ID: testResult, SHA256: contract.SHA256(strings.Repeat("e", 64)), Schema: `{}`, Wire: `{}`,
		RoutingKeys: []contract.StageOutcome{contract.StageOutcomeDone, contract.StageOutcomeBlocked}, Question: true,
	}})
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
			Gates: contract.ConfigGates{
				AllowedActors: contract.ConfigGatesAllowedActors{
					Decision: []contract.ActorName{"maintainer"},
					Failure:  []contract.ActorName{"maintainer"},
				}, DeadlineS: contract.ConfigGatesDeadlineS{Decision: 3600}},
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
			Capacity: contract.ConfigCapacity{
				"agent": {CPUTokens: 1, MemMiB: 3072},
				"light": {CPUTokens: 1, MemMiB: 512},
			},
			Images: contract.ConfigImages{"agent": {Ref: "localhost/faro-agent@sha256:" + strings.Repeat("c", 64)}},
			Roles: contract.ConfigRoles{
				"dev": {
					PermissionCeiling: []contract.Permission{contract.PermissionRo},
					WorkTypes:         []contract.Key{"research"},
				},
			},
		},
		AgentSkillsCommit: contract.GitSHA(strings.Repeat("a", 40)),
	}
}

func TestExtendBudgetFlowsThroughGateAnswerToResumedRun(t *testing.T) {
	env := testEnv(t, false)
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000001")
	maintainer := contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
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

	out := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, maintainer, contract.EventPayloadTaskSubmitted{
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
		CLI:       contract.CLISubscription,
		Model:     "primary-model",
		Effort:    contract.EffortHigh,
		AccountID: "primary-account",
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
	out = apply(out.State, 5, "2026-11-26T10:02:00Z", contract.EventKindGateAnswered, nil, maintainer, contract.EventPayloadGateAnswered{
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
	maintainer := contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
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

	out := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, maintainer, contract.EventPayloadTaskSubmitted{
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
		CLI:       contract.CLISubscription,
		Model:     "primary-model",
		Effort:    contract.EffortHigh,
		AccountID: "primary-account",
		Source:    contract.RouteSourceRoutingTable,
	}
	out = apply(out.State, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &r1, sys, contract.EventPayloadStageRunAdmitted{Route: execRoute})
	out = apply(out.State, 4, "2026-11-26T10:01:00Z", contract.EventKindStageRunEnded, &r1, sys, contract.EventPayloadStageRunEnded{
		State:       contract.TerminalStageRunStateSucceeded,
		Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{
			Schema:     testResult,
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

	// With decision_auto_default=true, agent may select the generated fixed
	// stopping cancel default without placing cancel in its own options; system resolves at deadline.
	out2 := apply(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, maintainer, contract.EventPayloadTaskSubmitted{
		Spec: contract.TaskSpec{
			Schema:         "faro.task-spec.v1",
			Title:          "t2",
			BriefMD:        "b2",
			PriorityClass:  contract.PriorityClassP2,
			Tier:           contract.TierM,
			WorkType:       "research",
			IdempotencyKey: "k2-cancel",
		},
		WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: contract.SHA256(strings.Repeat("b", 64))},
		SubmitSHA256: contract.SHA256(strings.Repeat("c", 64)),
	})
	out2 = apply(out2.State, 2, "2026-11-26T10:00:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	r2 := out2.State.Runs[0].Record.ID
	out2 = apply(out2.State, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &r2, sys, contract.EventPayloadStageRunAdmitted{Route: execRoute})
	out2 = apply(out2.State, 4, "2026-11-26T10:01:00Z", contract.EventKindStageRunEnded, &r2, sys, contract.EventPayloadStageRunEnded{
		State:       contract.TerminalStageRunStateSucceeded,
		Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{
			Schema:     testResult,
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
					"default_option": "cancel",
					"options":        []any{map[string]any{"id": "go", "label": "Go"}},
				},
			},
		},
	})
	g2 := out2.State.Gates[0]
	const deadline = "2026-11-26T11:01:00.000000000Z"
	if g2.Kind != contract.GateKindDecision || g2.DefaultOption != "cancel" || g2.Deadline == nil || *g2.Deadline != deadline {
		t.Fatalf("decision gate = %+v, want timed decision gate with cancel default at %s", g2, deadline)
	}
	early := apply(out2.State, 5, "2026-11-26T11:00:59.999999999Z", contract.EventKindGateAnswered, nil, sys, contract.EventPayloadGateAnswered{
		GateID: g2.ID,
		Option: "cancel",
	})
	if len(early.Derived) != 1 || early.Derived[0].Event.Kind != contract.EventKindEventRejected {
		t.Fatalf("expected early system timeout rejection, got %+v", early.Derived)
	}
	at := apply(out2.State, 6, "2026-11-26T11:01:00Z", contract.EventKindGateAnswered, nil, sys, contract.EventPayloadGateAnswered{
		GateID: g2.ID,
		Option: "cancel",
	})
	if at.State.Task.Record.State != contract.TaskStateCancelled {
		t.Fatalf("task state at deadline = %s, want cancelled", at.State.Task.Record.State)
	}
}

func TestStep3jPrinciplesUnit(t *testing.T) {
	env := testEnv(t, false)
	maintainer := contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	sha := contract.SHA256(strings.Repeat("b", 64))
	execRoute := &contract.Route{
		CLI:       contract.CLISubscription,
		Model:     "primary-model",
		Effort:    contract.EffortHigh,
		AccountID: "primary-account",
		Source:    contract.RouteSourceRoutingTable,
	}
	makeInv := func(n, inTok int) contract.Invocation {
		cost := contract.Decimal("0.91")
		return contract.Invocation{
			N:         n,
			Kind:      contract.InvocationKindInitial,
			StartedAt: "2026-11-26T10:00:05Z",
			Usage: contract.Usage{
				InputTokens:  inTok,
				OutputTokens: 3400,
				CostUSD:      &cost,
			},
			Stdout: contract.FileRef{Path: "runs/r1/inv-1.stdout", SHA256: sha, Bytes: 100},
			Stderr: contract.FileRef{Path: "runs/r1/inv-1.stderr", SHA256: sha, Bytes: 0},
		}
	}
	validDocBody := func() contract.EventPayloadStageRunEndedResultBody {
		return contract.EventPayloadStageRunEndedResultBody{
			"status":         "done",
			"title":          "t",
			"summary":        "s",
			"document_md":    "# d",
			"sources":        []any{},
			"findings":       []any{},
			"open_questions": []any{},
			"question":       nil,
		}
	}

	setupRunning := func(t *testing.T) (State, contract.UUID, contract.UUID, *seqIDs) {
		t.Helper()
		ids := &seqIDs{}
		taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000010")
		runStep := func(s State, seq contract.Seq, ts contract.Timestamp, kind contract.EventKind, runID *contract.UUID, actor contract.Actor, payload any) State {
			out, err := Apply(s, Input{
				Event: contract.EventRecord{
					Schema: "faro.event.v1", ID: ids.Next(), Seq: seq, Ts: ts, Kind: kind,
					TaskID: &taskID, StageRunID: runID, Actor: actor,
				},
				Payload: payload,
			}, env, ids)
			if err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			return out.State
		}
		s := runStep(State{}, 1, "2026-11-26T10:00:00Z", contract.EventKindTaskSubmitted, nil, maintainer, contract.EventPayloadTaskSubmitted{
			Spec: contract.TaskSpec{
				Schema: "faro.task-spec.v1", Title: "t", BriefMD: "b",
				PriorityClass: contract.PriorityClassP2, Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k-3j",
			},
			WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: sha},
			SubmitSHA256: sha,
		})
		s = runStep(s, 2, "2026-11-26T10:00:01Z", contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
		runID := s.Runs[0].Record.ID
		s = runStep(s, 3, "2026-11-26T10:00:02Z", contract.EventKindStageRunAdmitted, &runID, sys, contract.EventPayloadStageRunAdmitted{Route: execRoute})
		return s, taskID, runID, ids
	}

	t.Run("bad transcript preserves valid invocations", func(t *testing.T) {
		s, taskID, runID, ids := setupRunning(t)
		inv1 := makeInv(1, 12000)
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 4, Ts: "2026-11-26T10:01:00Z",
				Kind: contract.EventKindStageRunEnded, TaskID: &taskID, StageRunID: &runID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunEnded{
				State:       contract.TerminalStageRunStateSucceeded,
				Invocations: []contract.Invocation{inv1},
				Transcript:  &contract.TranscriptRef{Path: "transcript.jsonl", SHA256: sha, Bytes: 10, OffsetStart: 0, OffsetEnd: 10},
				Result: &contract.EventPayloadStageRunEndedResult{
					Schema: testResult, RoutingKey: contract.StageOutcomeDone, Body: validDocBody(),
				},
			},
		}, env, ids)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		rec := out.State.Runs[0].Record
		if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassProtocolError {
			t.Fatalf("want failed(protocol_error), got %+v", rec)
		}
		if rec.Transcript != nil || len(rec.Invocations) != 1 || rec.Invocations[0].Usage.InputTokens != 12000 {
			t.Fatalf("want nil transcript and preserved invocation accounting, got tr=%v invs=%+v", rec.Transcript, rec.Invocations)
		}
	})

	t.Run("duplicate invocation drops ambiguous N and preserves unique row and transcript", func(t *testing.T) {
		s, taskID, runID, ids := setupRunning(t)
		inv1 := makeInv(1, 12000)
		inv2 := makeInv(2, 90)
		tr := &contract.TranscriptRef{Path: "/var/log/faro/t.jsonl", SHA256: sha, Bytes: 10, OffsetStart: 0, OffsetEnd: 10}
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 4, Ts: "2026-11-26T10:01:00Z",
				Kind: contract.EventKindStageRunEnded, TaskID: &taskID, StageRunID: &runID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunEnded{
				State:       contract.TerminalStageRunStateSucceeded,
				Invocations: []contract.Invocation{inv1, inv2, inv1},
				Transcript:  tr,
				Result: &contract.EventPayloadStageRunEndedResult{
					Schema: testResult, RoutingKey: contract.StageOutcomeDone, Body: validDocBody(),
				},
			},
		}, env, ids)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		rec := out.State.Runs[0].Record
		if rec.State != contract.StageRunStateFailed || rec.Transcript == nil || rec.Transcript.Path != tr.Path {
			t.Fatalf("want failed(protocol_error) with preserved transcript, got %+v", rec)
		}
		if len(rec.Invocations) != 1 || rec.Invocations[0].N != 2 || rec.Invocations[0].Usage.InputTokens != 90 {
			t.Fatalf("want only unique invocation 2 preserved, got %+v", rec.Invocations)
		}
	})

	t.Run("stored envelope mismatch fails closed deterministically", func(t *testing.T) {
		s, taskID, runID, ids := setupRunning(t)
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 4, Ts: "2026-11-26T10:01:00Z",
				Kind: contract.EventKindStageRunEnded, TaskID: &taskID, StageRunID: &runID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunEnded{
				State:       contract.TerminalStageRunStateSucceeded,
				Invocations: []contract.Invocation{},
				Result: &contract.EventPayloadStageRunEndedResult{
					Schema: testResult, RoutingKey: contract.StageOutcomeDone, Body: validDocBody(),
				},
			},
		}, env, ids)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		(*out.State.Runs[0].Record.Result)["status"] = "blocked"
		delivID := out.State.Runs[1].Record.ID
		badOut, badErr := Apply(out.State, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 5, Ts: "2026-11-26T10:01:05Z",
				Kind: contract.EventKindStageRunAdmitted, TaskID: &taskID, StageRunID: &delivID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunAdmitted{
				RepoLease: &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"},
			},
		}, env, ids)
		if badErr == nil || len(badOut.Derived) != 0 || badOut.State.Task != nil {
			t.Fatalf("want fail-closed error and zero Output on a stored status other than its routing key, got err=%v out=%+v", badErr, badOut)
		}
	})

	t.Run("submitted title with NUL fails closed", func(t *testing.T) {
		ids := &seqIDs{}
		taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000011")
		out, err := Apply(State{}, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 1, Ts: "2026-11-26T10:00:00Z",
				Kind: contract.EventKindTaskSubmitted, TaskID: &taskID, Actor: maintainer,
			},
			Payload: contract.EventPayloadTaskSubmitted{
				Spec: contract.TaskSpec{
					Schema: "faro.task-spec.v1", Title: "\x00Proceed", BriefMD: "b",
					PriorityClass: contract.PriorityClassP2, Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k-nul",
				},
				WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: sha},
				SubmitSHA256: sha,
			},
		}, env, ids)
		if err == nil || out.State.Task != nil {
			t.Fatalf("want fail-closed error on NUL task title, got err=%v out=%+v", err, out)
		}
	})

	t.Run("backoff retry without predecessor fails closed", func(t *testing.T) {
		s, taskID, runID, ids := setupRunning(t)
		out, err := Apply(s, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 4, Ts: "2026-11-26T10:01:00Z",
				Kind: contract.EventKindStageRunEnded, TaskID: &taskID, StageRunID: &runID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunEnded{
				State:       contract.TerminalStageRunStateFailed,
				Invocations: []contract.Invocation{},
				Failure:     &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassTransient, Signature: sha},
			},
		}, env, ids)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		out.State.Runs = out.State.Runs[1:]
		retryID := out.State.Runs[0].Record.ID
		badOut, badErr := Apply(out.State, Input{
			Event: contract.EventRecord{
				Schema: "faro.event.v1", ID: ids.Next(), Seq: 5, Ts: "2026-11-26T10:02:00Z",
				Kind: contract.EventKindStageRunAdmitted, TaskID: &taskID, StageRunID: &retryID, Actor: sys,
			},
			Payload: contract.EventPayloadStageRunAdmitted{Route: execRoute},
		}, env, ids)
		if badErr == nil || badOut.State.Task != nil {
			t.Fatalf("want fail-closed error on missing backoff predecessor, got err=%v out=%+v", badErr, badOut)
		}
	})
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

func TestStep3kRulesUnit(t *testing.T) {
	t.Run("validNonNegativeDecimal matches JSON Schema minimum 0", func(t *testing.T) {
		for _, okLit := range []contract.Decimal{"0", "-0", "-0.0", "-0.000e+2", "0.91", "1e400"} {
			if !validNonNegativeDecimal(okLit) {
				t.Errorf("validNonNegativeDecimal(%q) = false, want true", okLit)
			}
		}
		for _, badLit := range []contract.Decimal{"", "-", "-0.01", "-0.91", "-1e-99", "+0", "01", "1.", ".5", "1e"} {
			if validNonNegativeDecimal(badLit) {
				t.Errorf("validNonNegativeDecimal(%q) = true, want false", badLit)
			}
		}
	})

	t.Run("delivery.v1 path bound is 471 runes so path@sha fits 512", func(t *testing.T) {
		sha40 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		okBody := map[string]any{
			"target":              "vault",
			"status":              "delivered",
			"ref":                 strings.Repeat("д", 471),
			"commit":              sha40,
			"blob":                sha40,
			"recovered":           false,
			"rejection":           nil,
			"front_matter_errors": []any{},
		}
		if err := validateDeliveryResultBody(okBody); err != nil {
			t.Fatalf("471-rune delivery ref rejected: %v", err)
		}
		gotRef, err := deliveryRefFromResult(contract.EventPayloadStageRunEndedResult{
			Schema: contract.OutputContractFaroDeliveryV1,
			Body:   okBody,
		})
		if err != nil || gotRef == nil || len([]rune(*gotRef)) != 512 {
			t.Fatalf("deliveryRefFromResult(471) = (%v, %v), want 512-rune ref", gotRef, err)
		}
		badBody := cloneMap(okBody)
		badBody["ref"] = strings.Repeat("д", 472)
		if err := validateDeliveryResultBody(badBody); err == nil {
			t.Error("472-rune delivery ref accepted")
		}
	})
}
