package task

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/landing"
)

// A landing batch is one repo's integrate runs, and the merged checks that follow them, riding together
// (core/landing): one member's run does the work and its result settles the others. A run's batch is the writer's to
// store beside its record.

// integrateRead is the integrate stage whose tip check stage def checks, ok false for every other stage.
func integrateRead(g *graph.Graph, def contract.WorkTypeStage) (contract.WorkTypeStage, bool) {
	if def.Kind != contract.StageKindCheck {
		return contract.WorkTypeStage{}, false
	}
	for _, from := range def.InputFrom {
		if src, ok := g.Stage(from); ok && src.Kind == contract.StageKindIntegrate {
			return src, true
		}
	}
	return contract.WorkTypeStage{}, false
}

// isLandingStage reports whether def's runs ride a batch: integrate, and the check of its tip.
func isLandingStage(g *graph.Graph, def contract.WorkTypeStage) bool {
	_, merged := integrateRead(g, def)
	return merged || def.Kind == contract.StageKindIntegrate
}

// tipTasks are the tasks whose changes the tip an integrate result built holds, in fold order.
func tipTasks(result *contract.StageRunRecordResult) []contract.UUID {
	if result == nil {
		return nil
	}
	var members []map[string]any
	switch list := (*result)["members"].(type) {
	case []map[string]any:
		members = list
	case []any:
		for _, m := range list {
			if member, ok := m.(map[string]any); ok {
				members = append(members, member)
			}
		}
	}
	var out []contract.UUID
	for _, m := range members {
		if stringField(m, "status") == string(contract.IntegrateMemberStatusUnchecked) {
			out = append(out, contract.UUID(stringField(m, "task_id")))
		}
	}
	return out
}

// sharedTip reports whether rec is an integrate run whose tip holds other tasks' changes too: its output is a tree to
// check, never this task's change.
func sharedTip(rec contract.StageRunRecord) bool {
	return rec.Kind == contract.StageKindIntegrate && len(tipTasks(rec.Result)) > 1
}

// redSharedTip reports whether run i of runs checked a shared tip and did not pass: a verdict that names no task, so
// it spends no task's edge bound. The integrate run it read is the newest succeeded one before it.
func redSharedTip(g *graph.Graph, runs []Run, i int) (contract.StageRunRecord, bool) {
	rec := runs[i].Record
	def, ok := g.Stage(rec.Stage)
	if !ok || rec.RoutingKey == nil || *rec.RoutingKey == contract.StageOutcomePassed {
		return contract.StageRunRecord{}, false
	}
	integrate, ok := integrateRead(g, def)
	if !ok {
		return contract.StageRunRecord{}, false
	}
	read := latestSucceededAmong(runs[:i], []contract.Key{integrate.ID})
	if read == nil || !sharedTip(*read) {
		return contract.StageRunRecord{}, false
	}
	return *read, true
}

// splitBatch sends a task whose shared tip went red back to integrate, in its half of the batch.
func splitBatch(s State, in Input, integrate contract.StageRunRecord, env Env, ids IDSource, closeRun *CloseRun) (Output, error) {
	half, ok := landing.Split(tipTasks(integrate.Result), s.Task.Record.ID)
	if !ok {
		return Output{}, errors.New("task: the checked tip does not hold the task")
	}
	stageDef, ok := env.Graph.Stage(integrate.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(integrate.Stage) + " not in graph")
	}
	s.Task.Record.CurrentStage = ptr(stageDef.ID)
	s.Task.Record.UpdatedAt = in.Event.Ts
	run, ev := newStageRun(&s, in, stageDef, contract.EventPayloadStageRunCreatedInputs{}, nil, nil, ids)
	run.Batch = half
	s.Runs = append(s.Runs, run)
	return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
}

// applyBatched follows what the batch a waiting run belongs to did: it took the run in, let it go, or its carrier's
// run ended and the result settles this one too, without the run ever having started.
func applyBatched(
	s State, in Input, inTS contract.Timestamp, p contract.EventPayloadStageRunBatched, env Env, ids IDSource,
) (Output, error) {
	if s.Task == nil || in.Event.StageRunID == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown task or run"), nil
	}
	rIdx := findRunIndex(s.Runs, *in.Event.StageRunID)
	if rIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown run"), nil
	}
	r := &s.Runs[rIdx]
	if isTerminalTask(s.Task.Record.State) || r.Record.State != contract.StageRunStateWaiting {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "run is not waiting"), nil
	}
	if (p.Result != nil) != (p.Change == contract.LandingBatchChangeSettled) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "a result comes with a settlement alone"), nil
	}
	switch p.Change {
	case contract.LandingBatchChangeJoined:
		r.Batch = p.BatchID
	case contract.LandingBatchChangeLeft:
		r.Batch = ""
	case contract.LandingBatchChangeSettled:
		return settleRider(s, in, inTS, rIdx, *p.Result, env, ids)
	default:
		return Output{}, errors.New("task: unknown landing batch change " + string(p.Change))
	}
	return Output{State: s}, nil
}

// settleRider ends a waiting member with the result its carrier's run produced for it, and follows the edge a run of
// its own would have followed.
func settleRider(
	s State, in Input, inTS contract.Timestamp, rIdx int, res contract.EventPayloadStageRunBatchedResult, env Env, ids IDSource,
) (Output, error) {
	ended := contract.EventPayloadStageRunEnded{
		State: contract.TerminalStageRunStateSucceeded, Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{
			Schema: res.Schema, RoutingKey: res.RoutingKey, Body: contract.EventPayloadStageRunEndedResultBody(res.Body),
			Output: res.Output, TreeSHA: res.TreeSHA,
		},
	}
	if err := validateEndedPayload(ended); err != nil {
		return Output{}, err
	}
	rec := &s.Runs[rIdx].Record
	stageDef, ok := env.Graph.Stage(rec.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(rec.Stage) + " not in graph")
	}
	if !validateSucceededResult(stageDef, *ended.Result, s.Gates, s.Runs, env) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "result does not fit the stage"), nil
	}
	recordRunSucceeded(rec, inTS, ended)
	ts, err := parseUTC(inTS)
	if err != nil {
		return Output{}, err
	}
	return followSuccessEdge(s, in, ts, *rec, *ended.Result, env, ids, nil)
}

// latestPassedAmong is the newest run of a stage inputFrom lists whose check passed, else nil: a red check of a
// shared tip may be newer and checks nothing for this task.
func latestPassedAmong(runs []Run, inputFrom []contract.Key) *contract.StageRunRecord {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if slices.Contains(inputFrom, rec.Stage) && rec.State == contract.StageRunStateSucceeded && rec.Result != nil &&
			rec.RoutingKey != nil && *rec.RoutingKey == contract.StageOutcomePassed {
			return rec
		}
	}
	return nil
}

// ownCheckStages are the check stages an integrate stage reads that check the task's change alone, not a merged tip.
func ownCheckStages(g *graph.Graph, integrate contract.WorkTypeStage) []contract.Key {
	return slices.DeleteFunc(slices.Clone(integrate.InputFrom), func(from contract.Key) bool {
		def, ok := g.Stage(from)
		return !ok || slices.Contains(def.InputFrom, integrate.ID)
	})
}

// MemberSpec is what the integrate job of a batch carries for the member whose run is runID, built from that task's
// own aggregate and graph: the change it folds, the tree its newest check passed and the landing's message and branch.
func MemberSpec(s State, runID contract.UUID, env Env) (contract.IntegrateMemberSpec, error) {
	var none contract.IntegrateMemberSpec
	rIdx := findRunIndex(s.Runs, runID)
	if s.Task == nil || rIdx < 0 {
		return none, errors.New("task: unknown batch member run " + string(runID))
	}
	stageDef, ok := env.Graph.Stage(s.Runs[rIdx].Record.Stage)
	if !ok || stageDef.Kind != contract.StageKindIntegrate {
		return none, errors.New("task: batch member " + string(runID) + " is no integrate run")
	}
	own := latestPassedAmong(s.Runs, ownCheckStages(env.Graph, stageDef))
	checked := latestPassedAmong(s.Runs, stageDef.InputFrom)
	if own == nil || checked == nil {
		return none, errors.New("task: integrate stage " + string(stageDef.ID) + " has no passed check to land")
	}
	commit := contract.GitSHA(stringField(*own.Result, "commit"))
	checkedCommit := contract.GitSHA(stringField(*checked.Result, "commit"))
	if commit == "" || checkedCommit == "" {
		return none, errors.New("task: input check recorded no commit")
	}
	m := contract.IntegrateMemberSpec{
		StageRunID: runID, TaskID: s.Task.Record.ID, TaskSeq: s.Task.Record.Seq,
		Commit: commit, DiffBase: commit, CheckedCommit: checkedCommit, CheckedBy: checked.ID,
		Message: integrateMessage(s, changeStages(env.Graph, stageDef)),
	}
	// A commit no output recorded has nothing to diff it from but itself.
	if base := diffBaseOf(s.Runs, commit); base != nil {
		m.DiffBase = *base
	}
	if branch, branchCommit := deliveredRef(s.Runs); branch != "" {
		m.TaskBranch, m.TaskBranchCommit = &branch, ptr(contract.GitSHA(branchCommit))
	}
	if _, routed := env.Graph.Next(stageDef.ID, contract.StageOutcomeConflictProtected); routed {
		m.ConflictProtected = ptr(true)
	}
	return m, nil
}
