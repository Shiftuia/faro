package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// testRight is the outcome a returned test author answers with to keep its tests (work-type edge test_return).
const testRight contract.StageOutcome = "test_right"

// testWrong is the outcome an implementer ends with when a protected test is wrong (work-type edge test_return).
const testWrong contract.StageOutcome = "test_wrong"

// noTests is the outcome a test author ends with when the criteria need no test; its tree must be unchanged.
const noTests contract.StageOutcome = "no_tests"

// rerun is the outcome an implementer ends with when an integrate run's red check is not its change's;
// its tree must be unchanged.
const rerun contract.StageOutcome = "rerun"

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

// finishHarvest harvests an rw-main job's done or blocked result, held by turns until its
// container has closed, and writes what the harvest decided: result.json with output set (or
// null for an unchanged blocked tree) and pending's own exit.json, or exit.json alone naming the
// refusal's class and reason, or protocol_error for any other harvest failure.
func (w *Worker) finishHarvest(ctx context.Context, job contract.Job, pending *pendingHarvest) error {
	runDir := string(job.Paths.RunDir)
	req, err := w.harvestRequest(ctx, job, pending.result)
	if err != nil {
		warnHarvestFailed(ctx, job, err)
		pending.out.Failure = failure(contract.FailureClassProtocolError, "harvest", nil)
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	}
	out, err := harvest.Harvest(ctx, req)
	var refusal *harvest.Refusal
	switch {
	case err == nil && out != nil && out.Dropped != nil:
		return w.finishDropped(ctx, job, pending, out)
	case err == nil:
		if out != nil {
			pending.result.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: out.Base, Commit: out.Commit, Ref: out.Ref}
		}
		if err := writeJSON(filepath.Join(runDir, resultFile), pending.result); err != nil {
			return err
		}
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	case errors.As(err, &refusal):
		pending.out.Failure = failure(refusal.Class, refusal.Reason, nil)
		pending.out.Failure.ValidatorErrors = refusalErrors(refusal)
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
		pending.out.Failure = failure(contract.FailureClassProtocolError, "harvest:"+step, nil)
		pending.out.Failure.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: step}}
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	}
}

// finishDropped writes the run whose harvest left protected test edits out of its tree: the result becomes the
// implementer's test_wrong return carrying their diff (task 6162), or, when no such result fits the job's schema, the
// refusal those edits were before, with the recorded output's ref removed.
func (w *Worker) finishDropped(ctx context.Context, job contract.Job, pending *pendingHarvest, out *harvest.Output) error {
	runDir := string(job.Paths.RunDir)
	converted, ok := testWrongOf(job, pending.result, out.Dropped)
	if !ok {
		w.deleteOutRefs(ctx, job)
		refusal := &harvest.Refusal{Class: contract.FailureClassPermissionViolation, Reason: "protected", Path: out.Dropped.Paths[0]}
		pending.out.Failure = failure(refusal.Class, refusal.Reason, nil)
		pending.out.Failure.ValidatorErrors = refusalErrors(refusal)
		return writeJSON(filepath.Join(runDir, exitFile), pending.out)
	}
	converted.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: out.Base, Commit: out.Commit, Ref: out.Ref}
	if err := writeJSON(filepath.Join(runDir, resultFile), converted); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), pending.out)
}

// refusalErrors is a refusal's validator errors: one per secret finding, naming file, line and rule and never the
// match, else the one error naming the refusal's path.
func refusalErrors(refusal *harvest.Refusal) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	if len(refusal.Findings) == 0 {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: refusal.Path, Keyword: refusal.Reason}}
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

// harvestRequest builds the harvest.Request of an rw-main job's done or blocked result: Base is
// job.Dev.Base, Prepare's own record of the checkout commit (run-isolation: "The base is Faro's
// record, not the workspace's"), never read from the workspace's own HEAD, which an agent's commit
// or moved HEAD there would change.
func (w *Worker) harvestRequest(
	ctx context.Context, job contract.Job, result *contract.EventPayloadStageRunEndedResult,
) (harvest.Request, error) {
	if job.Dev.Base == nil {
		return harvest.Request{}, errors.New("worker: harvest: job carries no dev.base")
	}
	repo := job.Repos[0]
	message, err := harvestMessage(job, result)
	if err != nil {
		return harvest.Request{}, err
	}
	h := job.Dev.Harvest
	// The job names a test return only for the two runs a return concerns (job.v1 dev.test_return).
	ret := job.Dev.TestReturn
	answer := ret != nil && ret.Side == contract.TestReturnSideAnswer
	testRerun := ret != nil && ret.Side == contract.TestReturnSideRerun
	return harvest.Request{
		Clone: string(repo.ClonePath), Workspace: string(job.Paths.Workspace),
		Scratch: filepath.Join(string(job.Paths.RunDir), "harvest"),
		Base:    *job.Dev.Base, Run: job.StageRunID, ProtectedBase: conflictMain(job),
		Protected: job.Dev.Protected, ProtectedExact: job.Dev.ProtectedExact, Sensitive: w.deps.SensitivePaths,
		Limits: harvest.Limits{MaxChangedFiles: h.MaxChangedFiles, MaxChangedBytes: h.MaxChangedBytes, MaxFileBytes: h.MaxFileBytes},
		Author: h.Author, When: w.deps.Now(), Message: message,
		RequireChange: result.RoutingKey == contract.StageOutcomeDone,
		// An implementer's edit of a protected test is a test_wrong return, never its landed change (finishDropped).
		DropProtectedExact: result.RoutingKey == contract.StageOutcomeDone || result.RoutingKey == testWrong,
		RecordUnchanged:    testRerun && result.RoutingKey == contract.StageOutcomeDone,
		RequireUnchanged: (answer && result.RoutingKey == testRight) ||
			result.RoutingKey == noTests || result.RoutingKey == rerun,
		Scanner: w.deps.SecretScanner, GitTimeout: w.deps.GitTimeout,
	}, nil
}

// harvestMessage builds the commit message of an rw-main run's harvest from its result's title
// and summary, with trailers naming the task, run and route so the commit alone identifies them.
func harvestMessage(job contract.Job, result *contract.EventPayloadStageRunEndedResult) (string, error) {
	title, ok := result.Body["title"].(string)
	if !ok {
		return "", errors.New("worker: harvest: result carries no title")
	}
	summary, ok := result.Body["summary"].(string)
	if !ok {
		return "", errors.New("worker: harvest: result carries no summary")
	}
	route := job.Spec.Agent.Route
	return fmt.Sprintf("%s\n\n%s\n\nFaro-Task: %s\nFaro-Run: %s\nFaro-Code: %s/%s\n",
		title, summary, job.TaskID, job.StageRunID, route.CLI, route.Model), nil
}

// conflictMain is the main commit an integrate conflict names when it is the run's input, else empty: the run
// rebased onto it, so its protected-path check compares against it and leaves main's own changes out.
func conflictMain(job contract.Job) contract.GitSHA {
	in := job.Spec.Agent.Inputs.StageResult
	if in == nil || in.Schema != contract.OutputContractFaroResultIntegrateV2 || in.RoutingKey != contract.StageOutcomeConflict {
		return ""
	}
	main, _ := in.Body["main"].(string)
	return contract.GitSHA(main)
}
