package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
)

// deleteOutRefs removes refs/faro/out/<job.StageRunID, 32 hex> from each of job's repos' clones:
// called once a failed or stopped end of a job with a repo commits, so a payload that recorded
// one and then crashed, or any other failed or stopped run, leaves nothing behind (run-isolation:
// "Out refs and crashes"). Absent is fine; a failure here is only logged, since GC prunes a ref
// this leaves behind once its task closes.
func (w *Worker) deleteOutRefs(ctx context.Context, job contract.Job) {
	// Only an rw-main run's harvest ever creates an out ref: every other job kind's repos never
	// hold one, so nothing here is reachable for them.
	if job.Dev == nil || len(job.Repos) == 0 {
		return
	}
	ref := "refs/faro/out/" + strings.ReplaceAll(string(job.StageRunID), "-", "")
	ctx = context.WithoutCancel(ctx)
	for _, repo := range job.Repos {
		if _, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "update-ref", "-d", ref); err != nil {
			slog.WarnContext(ctx, "worker_out_ref_removal_failed",
				"stage_run_id", string(job.StageRunID), "repo_id", string(repo.RepoID), "error", err.Error())
		}
	}
}

// keepsPartialTree is whether a run's end keeps its tree as a partial commit: a quota limit, the time budget or the
// stall watchdog stops the run midway, and the stage's next attempt, on any route, continues from what it did
// (run-isolation: "A stage continues from its partial", "A budget stop keeps its tree"). Every other failure
// retries fresh. With keepsRefusedTree, the two predicates that name the class.
func keepsPartialTree(cause *contract.EventPayloadStageRunEndedFailure) bool {
	return cause != nil && (cause.Class == contract.FailureClassLimit ||
		cause.Class == contract.FailureClassBudgetExhausted || cause.Class == contract.FailureClassStalled)
}

// keepsRefusedTree is whether a refused harvest keeps its tree as a partial: one refused for size did the work the
// stage asked for and only exceeded what one commit may hold, so the next attempt continues from it (run-isolation: "A
// size-refused harvest keeps its tree"). A no_change or gitlink refusal has no work worth continuing.
func keepsRefusedTree(refusal *harvest.Refusal) bool {
	return refusal.Class == contract.FailureClassHarvestRefused && refusal.Reason == harvest.ReasonLimit
}

// partialLimits are no limits: a partial is the stage's work in progress, never a commit that lands, so the size
// limits that refuse a harvest (or that the owner may raise at the gate) never refuse keeping it.
var partialLimits = harvest.Limits{MaxChangedFiles: math.MaxInt, MaxChangedBytes: math.MaxInt, MaxFileBytes: math.MaxInt}

// keepPartial harvests the tree of a run that ended without landing it, a stopped run or a size-refused harvest, into a
// partial commit on its own out ref and writes pending's exit.json with it as failure.partial_output; the end's class,
// signature and detail stay as pending holds them. The tree is checked as any harvest's but for the size limits (tree
// policy any: gitlink, protected paths, secret scan); a refusal or a failed step keeps nothing, never replaces the
// class, which the quota window and the failover read, and is logged without any secret match. An unchanged tree keeps
// nothing either.
func (w *Worker) keepPartial(ctx context.Context, job contract.Job, pending *pendingHarvest, title, summary string) error {
	req, err := w.harvestRequest(ctx, job, commitMessage(job, title, summary), contract.TreePolicyAny, harvest.RefuseProtected)
	var out *harvest.Output
	if err == nil {
		req.Limits = partialLimits
		out, err = harvest.Harvest(ctx, req)
	}
	var refusal *harvest.Refusal
	var stepErr *harvest.StepError
	switch {
	case err == nil && out != nil:
		pending.out.Failure.PartialOutput = &contract.PartialOutput{
			RepoID: job.Repos[0].RepoID, Base: out.Base, Start: job.Dev.Start, Commit: out.Commit, Ref: out.Ref,
		}
	case errors.As(err, &refusal):
		slog.WarnContext(ctx, "worker_partial_not_kept", "stage_run_id", string(job.StageRunID),
			"class", string(refusal.Class), "reason", refusal.Reason, "path", refusal.Path)
	case errors.As(err, &stepErr):
		slog.WarnContext(ctx, "worker_partial_not_kept", "stage_run_id", string(job.StageRunID), "step", stepErr.Step, "error", err.Error())
	case err != nil:
		slog.WarnContext(ctx, "worker_partial_not_kept", "stage_run_id", string(job.StageRunID), "error", err.Error())
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), exitFile), pending.out)
}

// finishHarvest harvests an rw-main job's done or blocked result, held by turns until its
// container has closed, and writes what the harvest decided: result.json with output set (or
// null for an unchanged blocked tree) and pending's own exit.json, or exit.json alone naming the
// refusal's class and reason, or protocol_error for any other harvest failure. A pending end
// without a result is a stopped run's (keepsPartialTree), kept as a partial; so is the tree of a harvest refused for
// size (keepPartial).
func (w *Worker) finishHarvest(ctx context.Context, job contract.Job, pending *pendingHarvest) error {
	if pending.result == nil {
		return w.keepPartial(ctx, job, pending, "Partial work of "+string(job.Stage)+", stopped before it finished",
			"Faro kept this tree when the run stopped before it finished; the stage's next attempt continues from it.")
	}
	runDir := string(job.Paths.RunDir)
	req, err := w.resultRequest(ctx, job, pending.result)
	if err != nil {
		warnHarvestFailed(ctx, job, err)
		pending.out.Failure = failure(contract.FailureClassProtocolError, "harvest", err.Error(), nil)
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	}
	out, err := harvest.Harvest(ctx, req)
	var refusal *harvest.Refusal
	switch {
	case err == nil && out != nil && out.ProtectedEdits != nil && req.OnProtected == harvest.KeepProtected:
		return w.finishProtectedPartial(ctx, job, pending, out)
	case err == nil && out != nil && out.ProtectedEdits != nil:
		return w.finishDropped(ctx, job, pending, out)
	case err == nil:
		if out != nil {
			pending.result.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: out.Base, Commit: out.Commit, Ref: out.Ref, TestWeakening: out.TestWeakening}
		}
		if err := writeJSON(filepath.Join(runDir, resultFile), pending.result); err != nil {
			return err
		}
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	case errors.As(err, &refusal):
		pending.out.Failure = failure(refusal.Class, refusal.Reason, refusal.Error(), nil)
		pending.out.Failure.ValidatorErrors = refusalErrors(refusal)
		if keepsRefusedTree(refusal) {
			return w.keepPartial(ctx, job, pending, "Partial work of "+string(job.Stage)+", refused for its size",
				"Faro kept this tree when its harvest was refused for size; the stage's next attempt continues from it.")
		}
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	default:
		warnHarvestFailed(ctx, job, err)
		// The failed step is the reason on the run's end; it also keys the signature, so two different harvest
		// failures never read as one.
		step := "harvest"
		var stepErr *harvest.StepError
		if errors.As(err, &stepErr) {
			step = stepErr.Step
		}
		if errors.Is(err, gitx.ErrKilled) && ctx.Err() == nil {
			// The host's trouble, not the agent's output: the ladder runs the stage again, signed by this run.
			pending.out.Failure = failure(contract.FailureClassTransient, string(job.StageRunID), err.Error(), nil)
			return writeJSON(filepath.Join(runDir, exitFile), pending.out)
		}
		pending.out.Failure = failure(contract.FailureClassProtocolError, "harvest:"+step, err.Error(), nil)
		pending.out.Failure.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: step}}
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	}
}

// finishDropped writes the run whose harvest left protected edits out of its tree: the result becomes faro's
// protected-edit result, carrying their diff (task 20166), or, when no such result fits its schema, the refusal those
// edits were before, with the recorded output's ref removed.
func (w *Worker) finishDropped(ctx context.Context, job contract.Job, pending *pendingHarvest, out *harvest.Output) error {
	runDir := string(job.Paths.RunDir)
	converted, ok := protectedEditOf(job, pending.result, out)
	if !ok {
		return w.refuseProtected(ctx, job, pending, out)
	}
	converted.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: out.Base, Commit: out.Commit, Ref: out.Ref, TestWeakening: out.TestWeakening}
	if err := writeJSON(filepath.Join(runDir, resultFile), converted); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), pending.out)
}

// finishProtectedPartial writes the run whose harvest kept its whole tree with protected edits in it (task 70469): no
// result, the run fails permission_violation naming the first path, and its partial_output holds the commit, its out
// ref and the evidence the owner decides on (partial_output.protected_edit), or, when the evidence does not fit its
// schema, the refusal those edits were before, with the recorded output's ref removed.
func (w *Worker) finishProtectedPartial(ctx context.Context, job contract.Job, pending *pendingHarvest, out *harvest.Output) error {
	summary, _ := pending.result.Body["summary"].(string)
	edit, ok := protectedPartialEdit(out.ProtectedEdits, summary)
	if !ok {
		return w.refuseProtected(ctx, job, pending, out)
	}
	refusal := &harvest.Refusal{Class: contract.FailureClassPermissionViolation, Reason: "protected", Path: out.ProtectedEdits.Paths[0]}
	pending.out.Failure = failure(refusal.Class, refusal.Reason, refusal.Error(), nil)
	pending.out.Failure.ValidatorErrors = refusalErrors(refusal)
	pending.out.Failure.PartialOutput = &contract.PartialOutput{
		RepoID: job.Repos[0].RepoID, Base: out.Base, Start: job.Dev.Start, Commit: out.Commit, Ref: out.Ref, ProtectedEdit: edit,
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), exitFile), pending.out)
}

// refuseProtected ends the run as a harvest that refused its protected edits does, for evidence no result or partial
// can carry: permission_violation naming the first path, the recorded output's ref removed.
func (w *Worker) refuseProtected(ctx context.Context, job contract.Job, pending *pendingHarvest, out *harvest.Output) error {
	w.deleteOutRefs(ctx, job)
	refusal := &harvest.Refusal{Class: contract.FailureClassPermissionViolation, Reason: "protected", Path: out.ProtectedEdits.Paths[0]}
	pending.out.Failure = failure(refusal.Class, refusal.Reason, refusal.Error(), nil)
	pending.out.Failure.ValidatorErrors = refusalErrors(refusal)
	return writeJSON(filepath.Join(string(job.Paths.RunDir), exitFile), pending.out)
}

// refusalErrors is a refusal's validator errors: one per secret finding, naming file, line and rule and never the
// match, else the one error naming the refusal's path, its keyword the reason and what tripped it (the failure gate
// and the retry's detail read it).
func refusalErrors(refusal *harvest.Refusal) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	if len(refusal.Findings) == 0 {
		keyword := refusal.Reason
		if refusal.Detail != "" {
			keyword += ": " + refusal.Detail
		}
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: refusal.Path, Keyword: keyword}}
	}
	errs := make([]contract.EventPayloadStageRunEndedFailureValidatorErrorsElem, len(refusal.Findings))
	for i, f := range refusal.Findings {
		errs[i] = contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{
			Path: f.File, Keyword: refusal.Reason, StartLine: &f.StartLine, RuleID: &f.RuleID,
		}
	}
	return errs
}

// warnHarvestFailed logs an rw-main harvest's own failure: no refusal of the tree, but an error
// no later check will repair (no scanner, a git call that failed, ...).
func warnHarvestFailed(ctx context.Context, job contract.Job, err error) {
	slog.WarnContext(ctx, "worker_harvest_failed", "stage_run_id", string(job.StageRunID), "error", err.Error())
}

// resultRequest is the harvest.Request of an rw-main job's result: the job's rule for the result's outcome decides what
// the harvest does with the tree and with a protected edit; the worker names no outcome.
func (w *Worker) resultRequest(
	ctx context.Context, job contract.Job, result *contract.EventPayloadStageRunEndedResult,
) (harvest.Request, error) {
	message, err := harvestMessage(job, result)
	if err != nil {
		return harvest.Request{}, err
	}
	rule, ok := job.Spec.Agent.Outcomes[string(result.RoutingKey)]
	if !ok || rule.TreePolicy == nil {
		return harvest.Request{}, errors.New("worker: harvest: job carries no tree policy for outcome " + string(result.RoutingKey))
	}
	// A protected edit a rule returns is never the run's landed change (finishDropped); one it does not return is kept
	// with the tree for the owner to decide (finishProtectedPartial).
	onProtected := harvest.KeepProtected
	if rule.ProtectedEdit != nil {
		onProtected = harvest.DropProtected
	}
	return w.harvestRequest(ctx, job, message, *rule.TreePolicy, onProtected)
}

// harvestRequest builds the harvest.Request of an rw-main job's tree, the one owner of its limits, protected and
// sensitive paths and scanner: Base is job.Dev.Base, Prepare's own record of the checkout commit (run-isolation: "The
// base is Faro's record, not the workspace's"), never read from the workspace's own HEAD, which an agent's commit or
// moved HEAD there would change.
func (w *Worker) harvestRequest(
	ctx context.Context, job contract.Job, message string, policy contract.TreePolicy, onProtected harvest.ProtectedMode,
) (harvest.Request, error) {
	if job.Dev.Base == nil {
		return harvest.Request{}, errors.New("worker: harvest: job carries no dev.base")
	}
	repo := job.Repos[0]
	main, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), mainFile))
	if err != nil {
		return harvest.Request{}, fmt.Errorf("worker: harvest: main pin: %w", err)
	}
	h := job.Dev.Harvest
	return harvest.Request{
		Clone: string(repo.ClonePath), Workspace: string(job.Paths.Workspace),
		Scratch: filepath.Join(string(job.Paths.RunDir), "harvest"),
		Base:    *job.Dev.Base, Run: job.StageRunID, Start: startOf(job), Main: contract.GitSHA(main),
		Protected: job.Dev.Protected, ProtectedExact: job.Dev.ProtectedExact, Sensitive: w.deps.SensitivePaths,
		Limits: harvest.Limits{MaxChangedFiles: h.MaxChangedFiles, MaxChangedBytes: h.MaxChangedBytes, MaxFileBytes: h.MaxFileBytes},
		Author: h.Author, When: w.deps.Now(), Message: message,
		TreePolicy: policy, OnProtected: onProtected,
		Scanner: w.deps.SecretScanner, GitTimeout: w.deps.GitTimeout,
	}, nil
}

// harvestMessage builds the commit message of an rw-main run's harvest from its result's title
// and summary.
func harvestMessage(job contract.Job, result *contract.EventPayloadStageRunEndedResult) (string, error) {
	title, ok := result.Body["title"].(string)
	if !ok {
		return "", errors.New("worker: harvest: result carries no title")
	}
	summary, ok := result.Body["summary"].(string)
	if !ok {
		return "", errors.New("worker: harvest: result carries no summary")
	}
	return commitMessage(job, title, summary), nil
}

// commitMessage is a harvest commit's message: title and summary with trailers naming the task, run and route so the
// commit alone identifies them.
func commitMessage(job contract.Job, title, summary string) string {
	route := job.Spec.Agent.Route
	return fmt.Sprintf("%s\n\n%s\n\nFaro-Task: %s\nFaro-Run: %s\nFaro-Code: %s/%s\n",
		title, summary, job.TaskID, job.StageRunID, route.CLI, route.Model)
}

// startOf is the start commit Prepare published for a rebased run, else empty: the harvest checks against its tree.
func startOf(job contract.Job) contract.GitSHA {
	if job.Dev.Start == nil {
		return ""
	}
	return *job.Dev.Start
}
