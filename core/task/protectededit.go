package task

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// handedEditFits is whether res, faro's protected-edit result of a run of stageDef, is one the declaration's rules
// return (task 20166): it names paths, the outcome its agent ended on has a rule that returns protected edits as
// res's own outcome, and the agent's own result, kept whole as its member, keeps that outcome's other rules.
func handedEditFits(
	g *graph.Graph, stageDef contract.WorkTypeStage, runs []Run, res contract.EventPayloadStageRunEndedResult,
) bool {
	outcome, _ := res.Body["outcome"].(string)
	own, _ := res.Body["result"].(map[string]any)
	paths, _ := res.Body["paths"].([]any)
	rule, ok := resolveOutcomes(g, stageDef, runs)[outcome]
	if !ok || own == nil || len(paths) == 0 || rule.ProtectedEdit == nil || *rule.ProtectedEdit != res.RoutingKey {
		return false
	}
	return outcomeFits(g, stageDef, runs, contract.EventPayloadStageRunEndedResult{
		Schema: stageDef.Agent.ResultSchema, RoutingKey: contract.StageOutcome(outcome), Body: own, Output: res.Output,
	})
}

// openProtectedEditGate opens the decision gate a protected_return edge leads to: res is faro's protected-edit result
// of an execute stage or an integrate result ended conflict_protected, so the question is faro's own, built from its
// paths and, for a protected edit, as much of its diff as fits, and the gate offers owner_resolved beside cancel.
func openProtectedEditGate(
	s State, in Input, inTS time.Time, runID contract.UUID, stage contract.Key, res contract.EventPayloadStageRunEndedResult,
	env Env, ids IDSource, closeRun *CloseRun,
) (Output, error) {
	spec, ok := gateKindTable(contract.GateKindDecision)
	if !ok {
		return Output{}, errors.New("task: missing decision gate spec")
	}
	rawPaths, _ := res.Body["paths"].([]any)
	paths := make([]contract.RelPath, 0, len(rawPaths))
	names := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		if p, ok := raw.(string); ok {
			paths = append(paths, contract.RelPath(p))
			names = append(names, p)
		}
	}
	if len(paths) == 0 {
		return Output{}, errors.New("task: a protected handoff names no path")
	}
	head := string(stage) + " handed on a change to protected paths: " + strings.Join(names, ", ") +
		".\nAnswer owner_resolved once the change is made or refused, or cancel the task."
	diff, _ := res.Body["diff"].(string)
	question := protectedQuestion(head, "", diff)
	opts := decisionOptions(spec, contract.ContextSourceProtectedEdit)
	// The owner's silence stops the task: the default is cancel, a decision row's own agent default being no one's here.
	def := contract.Key(contract.AutoDefaultOptionCancel)
	var deadline *contract.Timestamp
	if env.Graph.DecisionAutoDefault() && isAutoApplicableDefault(contract.GateKindDecision, opts, def) {
		dl, err := addSecondsChecked(inTS, env.Config.Gates.DeadlineS.Decision)
		if err != nil {
			return Output{}, err
		}
		deadline = &dl
	}
	ctx := contract.Context{Source: contract.ContextSourceProtectedEdit, StageRunID: ptr(runID), ProtectedPaths: paths}
	return appendGate(s, in, &runID, contract.GateKindDecision, question, opts, def, deadline, ctx, env, ids, closeRun)
}

// protectedQuestion is a protected-edit gate's question: head (the paths and the answers), the run's own reason when it
// gave one, then as much of the diff as the question's bound holds. A text the gate's question rule refuses (a diff the
// worker's sanitising left something in) keeps head alone.
func protectedQuestion(head, reason, diff string) string {
	question := head
	if reason != "" {
		question += "\n\nReason of the run: " + reason
	}
	if diff != "" {
		question += "\n\n" + diff
	}
	question = clipRunes(question, questionMaxRunes)
	if !validQuestionText(question) {
		question = clipRunes(head, questionMaxRunes)
	}
	return question
}

// openProtectedPartialGate opens the failure gate of a run that ended failed(permission_violation) keeping its tree
// as a partial with protected_edit (task 70469): the owner decides at once whether the protected edits stand, so the
// ladder never retries it. Its answer drives the stage's next attempt (protectedVerdict).
func openProtectedPartialGate(
	s State, in Input, inTS time.Time, run contract.StageRunRecord, env Env, ids IDSource, closeRun *CloseRun,
) (Output, error) {
	pe := run.PartialOutput.ProtectedEdit
	names := make([]string, len(pe.Paths))
	for i, p := range pe.Paths {
		names[i] = string(p)
	}
	head := string(run.Stage) + " finished its work but changed protected paths: " + strings.Join(names, ", ") +
		", kept as a partial.\nAnswer approve_protected to accept the edits as your own, reject_protected (the default) " +
		"to revert them and continue, or cancel the task."
	ctx := contract.Context{
		Source: contract.ContextSourceProtectedPartial, StageRunID: ptr(run.ID), ProtectedPaths: slices.Clone(pe.Paths),
	}
	return openFailureGate(s, in, inTS, run.ID, protectedQuestion(head, pe.Reason, pe.Diff), ctx, env, ids, closeRun)
}

// protectedVerdict is the continuation's verdict on the protected edits of the partial run kept: approve only when
// the newest answered gate of that run chose approve_protected, anything else (reject_protected, no answer) reverts
// them. The one reader of the answer: Prepare only executes it.
func protectedVerdict(gates []contract.GateRecord, run contract.UUID) contract.JobReposElemCheckoutContinuationProtectedVerdict {
	for _, g := range slices.Backward(gates) {
		if g.StageRunID != nil && *g.StageRunID == run && g.Answer != nil {
			if g.Answer.Option == contract.Key(contract.OptionsFailureApproveProtected) {
				return contract.JobReposElemCheckoutContinuationProtectedVerdictApprove
			}
			break
		}
	}
	return contract.JobReposElemCheckoutContinuationProtectedVerdictReject
}
