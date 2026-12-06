package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// pipelineFact is one stored run's bare facts: enough to compute its stage's pipeline node
// without loading its full record, so a list read needs no per-task load.
type pipelineFact struct {
	stage   contract.Key
	attempt int
	state   contract.StageRunState
	failure *contract.FailureClass
}

// runSeconds is the one rule for a run's running_s as a read reports it, shared by the task detail
// and every summary so their totals agree: a live run (started, not ended) runs to now; a run with
// an invocation or one that never started keeps its stored value, the invocations' sum; any other
// ended run, a check or a deliver or one that failed before its agent started, ran from started to
// ended. A timestamp that does not parse counts as no span.
func runSeconds(stored int, started, ended *contract.Timestamp, hasInvocation bool, now contract.Timestamp) int {
	if started == nil {
		return stored
	}
	end := now
	if ended != nil {
		if hasInvocation {
			return stored
		}
		end = *ended
	}
	from, err1 := time.Parse(time.RFC3339Nano, string(*started))
	to, err2 := time.Parse(time.RFC3339Nano, string(end))
	if err1 != nil || err2 != nil || to.Before(from) {
		return 0
	}
	return int(to.Sub(from) / time.Second)
}

// pipelineNodes builds one node per stage of decl, in graph order: a node's attempt and state are
// its stage's highest attempt and that attempt's state (unique per (task, stage) in the DDL);
// last_failure_class is the class of the stage's highest failed attempt, kept once a later attempt
// succeeds. A stage with no run reads null, 0, null. A task detail and every list summary call
// this with the same facts, so their pipelines cannot drift.
func pipelineNodes(decl contract.WorkType, runs []pipelineFact) []contract.PipelineNode {
	byStage := make(map[contract.Key][]pipelineFact, len(decl.Stages))
	for _, r := range runs {
		byStage[r.stage] = append(byStage[r.stage], r)
	}
	kinds := make(map[contract.Key]contract.StageKind, len(decl.Stages))
	for _, s := range decl.Stages {
		kinds[s.ID] = s.Kind
	}
	order := graph.Order(decl)
	out := make([]contract.PipelineNode, 0, len(order))
	for _, stage := range order {
		node := contract.PipelineNode{Stage: stage, Kind: kinds[stage]}
		var latestAttempt, latestFailedAttempt int
		var latestState contract.StageRunState
		var latestFailureClass *contract.FailureClass
		for _, f := range byStage[stage] {
			if f.attempt > latestAttempt {
				latestAttempt, latestState = f.attempt, f.state
			}
			if f.state == contract.StageRunStateFailed && f.attempt > latestFailedAttempt {
				latestFailedAttempt, latestFailureClass = f.attempt, f.failure
			}
		}
		if latestAttempt > 0 {
			state := latestState
			node.Attempt, node.State = latestAttempt, &state
		}
		node.LastFailureClass = latestFailureClass
		out = append(out, node)
	}
	return out
}

// summaryTotals is one task's batched pipeline, running time and usage, attached to every
// summary that names it.
type summaryTotals struct {
	pipeline []contract.PipelineNode
	// unavailable marks a task whose declaration cannot be read: its pipeline is empty.
	unavailable *contract.PipelineUnavailable
	runningS    int
	usage       contract.Usage
}

// taskRef names a task and the sha256 of its pinned work type.
type taskRef struct {
	id  string
	sha string
}

// summaryTotalsFor reads every listed task's runs and invocation usage in one statement each,
// however many tasks are listed, decoding each distinct work type's declaration once. TaskList
// and Queue share it, so a summary's pipeline and totals cannot differ from the task's own.
func (w *writer) summaryTotalsFor(ctx context.Context, tasks []taskRef, now contract.Timestamp) (map[string]summaryTotals, error) {
	out := make(map[string]summaryTotals, len(tasks))
	if len(tasks) == 0 {
		return out, nil
	}
	ids := make([]string, len(tasks))
	shaByTask := make(map[string]string, len(tasks))
	shas := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i], shas[i] = t.id, t.sha
		shaByTask[t.id] = t.sha
	}
	decls, unreadable, err := w.declarationsByShas(ctx, distinctShas(shas))
	if err != nil {
		return nil, err
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("engine: summary totals task ids: %w", err)
	}
	runs, err := w.q.RunsForTasks(ctx, string(idsJSON))
	if err != nil {
		return nil, err
	}
	facts := make(map[string][]pipelineFact, len(tasks))
	runningS := make(map[string]int, len(tasks))
	for _, r := range runs {
		facts[r.TaskID] = append(facts[r.TaskID], pipelineFact{
			stage: contract.Key(r.Stage), attempt: int(r.Attempt), state: contract.StageRunState(r.State),
			failure: optional[contract.FailureClass](r.FailureClass),
		})
		runningS[r.TaskID] += runSeconds(int(r.RunningS), optional[contract.Timestamp](r.StartedAt),
			optional[contract.Timestamp](r.EndedAt), r.HasInvocation == 1, now)
	}
	invocations, err := w.q.InvocationUsageForTasks(ctx, string(idsJSON))
	if err != nil {
		return nil, err
	}
	sums := make(map[string]*usageSum, len(tasks))
	for _, i := range invocations {
		s, ok := sums[i.TaskID]
		if !ok {
			s = &usageSum{}
			sums[i.TaskID] = s
		}
		usage := contract.Usage{
			InputTokens: int(i.InputTokens), OutputTokens: int(i.OutputTokens),
			CacheReadTokens: int(i.CacheReadTokens), CacheWriteTokens: int(i.CacheWriteTokens),
			ReasoningTokens: optionalInt[int](i.ReasoningTokens), CostUSD: optional[contract.Decimal](i.CostUsd),
			Partial: i.UsagePartial == 1,
		}
		if err := s.add(usage); err != nil {
			return nil, err
		}
	}
	for _, t := range tasks {
		usage := contract.Usage{}
		if s, ok := sums[t.id]; ok {
			if usage, err = s.usage(); err != nil {
				return nil, err
			}
		}
		sha := shaByTask[t.id]
		totals := summaryTotals{pipeline: []contract.PipelineNode{}, unavailable: unreadable[sha], runningS: runningS[t.id], usage: usage}
		if totals.unavailable == nil {
			totals.pipeline = pipelineNodes(decls[sha], facts[t.id])
		}
		out[t.id] = totals
	}
	return out, nil
}
