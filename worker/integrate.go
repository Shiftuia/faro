package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
)

const (
	// integrateMaxAttempts bounds the fetches of main one run makes: main moving between a fetch and the push starts
	// the landing over, and a third move leaves it to the retry ladder.
	integrateMaxAttempts = 3
	// integrateScan bounds the commits of main looked at for an earlier landing of the task.
	integrateScan = 256
	// receivePack makes a push to the owner's checked-out main also move the owner's work tree (updateInstead), refused
	// when that tree is not clean or main is not a fast-forward, so the owner never holds a main that disagrees with
	// their files.
	receivePack = "git -c receive.denyCurrentBranch=updateInstead receive-pack"
)

// integrateFailure is an integrate run that could not decide: no result, a failure class for the retry ladder.
type integrateFailure struct {
	class  contract.FailureClass
	detail string
	cause  error
}

func (f *integrateFailure) Error() string {
	return string(f.class) + ": " + f.detail + ": " + f.cause.Error()
}
func (f *integrateFailure) Unwrap() error { return f.cause }

// atStep names the step a plain error came from, so the run's recorded end says where it stopped; a typed failure
// keeps its own class and detail.
func atStep(step string, err error) error {
	var f *integrateFailure
	if err == nil || errors.As(err, &f) {
		return err
	}
	return &integrateFailure{class: contract.FailureClassProtocolError, detail: step, cause: err}
}

// execIntegrate lands the job's checked commit on the main branch of the repo's declared remote, then moves the
// live_path's main to it, and writes what it found: result.json a faro/result.integrate.v4 value with routing_key =
// status (an unchecked one with the merged commit as its output), or exit.json a typed failure. No CLI process and no
// container runs for this job: it lands only a tree a check passed.
func (w *Worker) execIntegrate(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	end := func(class contract.FailureClass, detail, keyword, reason string) error {
		out.Failure = failure(class, detail, reason, nil)
		// The step is the run's reason, as for a harvest (task 1596): the journal alone left task 3051's failure blank.
		out.Failure.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: keyword}}
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	if len(job.Repos) != 1 || job.Dev == nil || job.Dev.Base == nil || job.Repos[0].Checkout == nil ||
		job.Repos[0].Checkout.DiffBase == nil || job.Repos[0].LivePath == nil {
		return end(contract.FailureClassProtocolError, "integrate", "integrate", "the integrate job is incomplete")
	}
	result := contract.IntegrateResult{Status: contract.IntegrateStatusSkipped, Main: *job.Dev.Base, Attempts: 1,
		Paths: []contract.RelPath{}}
	// A repo contract that opts out of integrating ends the run skipped (Prepare read it from the main branch).
	if opted := job.Spec.Integrate.OptedOut; opted == nil || !*opted {
		var err error
		if result, err = w.integrate(ctx, job); err != nil {
			if ctx.Err() != nil {
				out.Interrupted = true
				return writeJSON(filepath.Join(runDir, exitFile), out)
			}
			slog.WarnContext(ctx, "worker_integrate_failed", "stage_run_id", string(job.StageRunID), "error", err.Error())
			var f *integrateFailure
			if errors.As(err, &f) {
				if errors.Is(err, gitx.ErrKilled) {
					// Signed by its own run so that a ladder is not cut short by the same-failure breaker.
					return end(contract.FailureClassTransient, string(job.StageRunID), f.detail, err.Error())
				}
				return end(f.class, f.detail, f.detail, err.Error())
			}
			return end(contract.FailureClassProtocolError, "integrate", "integrate", err.Error())
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	stored := contract.EventPayloadStageRunEndedResult{
		Schema: contract.OutputContractFaroResultIntegrateV4, RoutingKey: contract.StageOutcome(result.Status),
		Body: contract.EventPayloadStageRunEndedResultBody(body),
	}
	if result.Status == contract.IntegrateStatusUnchecked {
		// The merged commit is the next check's checkout: recorded like an implement's output, on the main it was built on.
		stored.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: result.Main, Commit: *result.Commit,
			Ref: outRefOf(job.StageRunID)}
	}
	if err := writeJSON(filepath.Join(runDir, resultFile), stored); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), out)
}

// integration is one integrate run's landing: the checked commit squashed onto the remote's main and, when that tree
// is the tree the check passed, pushed to the remote fast-forward only and then fast-forwarded into the live_path.
type integration struct {
	w       *Worker
	job     contract.Job
	repo    contract.JobReposElem
	clone   string
	remote  string
	live    string
	mainRef string
}

// integrate runs the landing, starting over from a new fetch each time main moves before the push.
func (w *Worker) integrate(ctx context.Context, job contract.Job) (contract.IntegrateResult, error) {
	repo := job.Repos[0]
	remote := job.Spec.Integrate.Remote
	run := &integration{w: w, job: job, repo: repo, clone: string(repo.ClonePath), remote: remote, live: string(*repo.LivePath),
		mainRef: "refs/faro/live/" + strings.ReplaceAll(string(job.StageRunID), "-", "")}
	defer func() {
		_, _ = runGit(context.WithoutCancel(ctx), w.deps.GitTimeout, run.clone, "update-ref", "--no-deref", "-d", run.mainRef)
	}()
	for attempt := 1; attempt <= integrateMaxAttempts; attempt++ {
		result, moved, err := run.attempt(ctx, attempt)
		if err != nil || !moved {
			return result, err
		}
	}
	return contract.IntegrateResult{}, &integrateFailure{class: contract.FailureClassTransient, detail: "main kept moving",
		cause: errors.New("main moved on every attempt")}
}

// transient is a failure of the live_path or the clone that a later run may not meet again.
func transient(detail string, err error) error {
	return &integrateFailure{class: contract.FailureClassTransient, detail: detail, cause: err}
}

// attempt is one landing from one fetch of main; moved reports that main moved before the push, so none was made.
func (run *integration) attempt(ctx context.Context, n int) (result contract.IntegrateResult, moved bool, err error) {
	w, co := run.w, run.repo.Checkout
	result = contract.IntegrateResult{Attempts: n, Paths: []contract.RelPath{}}
	main := string(run.repo.MainBranch)
	// The remote's main is the base, the same fetch (credential helper, time limit, clone lock) every run makes.
	if err := w.fetch(ctx, run.repo, run.remote, "+refs/heads/"+main+":"+run.mainRef); err != nil {
		if ctx.Err() != nil {
			return result, false, err
		}
		return result, false, transient("fetch", err)
	}
	head, err := run.rev(ctx, run.mainRef)
	if err != nil {
		return result, false, atStep("main rev", err)
	}
	result.Main = head
	if landed, err := run.landedBefore(ctx, head); err != nil {
		return result, false, atStep("landed scan", err)
	} else if landed != "" {
		result, err := run.finishLanded(ctx, result, landed)
		return result, false, atStep("landed commit", err)
	}
	// A conflict lists its paths; the clean merge's tree is built in the clone's object store.
	tree, conflicted, mergeErr := w.mergeChange(ctx, run.clone, head, co.Commit)
	switch {
	case mergeErr != nil:
		return result, false, atStep("merge", mergeErr)
	case len(conflicted) > 0:
		result.Status, result.Paths = contract.IntegrateStatusConflict, conflictedPaths(conflicted)
		if run.protectedConflict(result.Paths) {
			result.Status = contract.IntegrateStatusConflictProtected
		}
		// The returned implement run reads main's head from Faro's clone; this run's live ref is deleted when it ends,
		// so its out ref (kept until the task closes) holds the commit.
		_, err := runGit(ctx, w.deps.GitTimeout, run.clone, "update-ref", outRefOf(run.job.StageRunID), string(head))
		return result, false, atStep("conflict ref", err)
	}
	merged, err := run.squash(ctx, tree, head)
	if err != nil {
		return result, false, atStep("squash", err)
	}
	result.Commit = &merged
	// Only the exact tree a check passed lands; a main that moved since gives another tree, which a check stage
	// checks first (task 48775).
	checked, err := run.tree(ctx, co.Commit)
	if err != nil {
		return result, false, atStep("checked tree", err)
	}
	if tree != checked {
		result.Status = contract.IntegrateStatusUnchecked
		return result, false, nil
	}
	result.CheckedBy = &co.FromRun
	return run.push(ctx, result, head)
}

// protectedConflict reports whether the declaration routes conflict_protected and one of paths is a path the
// returned run may not edit: the rule Prepare's rebase refuses a conflicted path by, so a conflict ends where its
// markers can be resolved.
func (run *integration) protectedConflict(paths []contract.RelPath) bool {
	spec := run.job.Spec.Integrate
	if spec.ConflictProtected == nil || !*spec.ConflictProtected {
		return false
	}
	return slices.ContainsFunc(paths, func(p contract.RelPath) bool {
		return harvest.Protects(run.job.Dev.Protected, run.job.Dev.ProtectedExact, string(p))
	})
}

// landedBefore is the commit of main's first-parent history since the task's branch left it whose message is the one this
// task's landing writes: an earlier run of this integrate stage pushed it and died before it ended. Empty when main
// holds no such landing. shortcut: the newest integrateScan commits only, a longer history is landed again.
func (run *integration) landedBefore(ctx context.Context, head contract.GitSHA) (contract.GitSHA, error) {
	raw, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "log", "--first-parent", "-z", "--format=%H%n%B",
		"--max-count="+strconv.Itoa(integrateScan), string(run.repo.Checkout.Commit)+".."+string(head))
	if err != nil {
		return "", err
	}
	want := strings.TrimRight(run.job.Spec.Integrate.Message, "\n")
	for record := range strings.SplitSeq(string(raw), "\x00") {
		sha, message, _ := strings.Cut(strings.TrimLeft(record, "\n"), "\n")
		if sha != "" && strings.TrimRight(message, "\n") == want {
			return contract.GitSHA(sha), nil
		}
	}
	return "", nil
}

// finishLanded ends the run on the landing main already holds: an earlier run of this stage pushed it and died. Its
// tree must be the tree the check passed, as a new landing's is, and the task's branch goes as after a push.
func (run *integration) finishLanded(
	ctx context.Context, result contract.IntegrateResult, landed contract.GitSHA,
) (contract.IntegrateResult, error) {
	parent, err := run.rev(ctx, string(landed)+"^")
	if err != nil {
		return result, err
	}
	co := run.repo.Checkout
	checked, err := run.tree(ctx, co.Commit)
	if err != nil {
		return result, err
	}
	if got, err := run.tree(ctx, landed); err != nil || got != checked {
		return result, transient("landed commit", errors.New("main's landing of the task is not the tree its check passed"))
	}
	// A run that died between the remote's push and the live_path's catch-up finishes the catch-up here.
	if err := run.followLive(ctx, landed); err != nil {
		return result, err
	}
	run.deleteBranch(ctx)
	result.Status, result.Main, result.Commit, result.CheckedBy = contract.IntegrateStatusLanded, parent, &landed, &co.FromRun
	return result, nil
}

// squash is the merged tree as one commit on head with the task's message, kept by the run's out ref in Faro's clone
// whether or not it lands; a tree main already holds is no commit at all.
func (run *integration) squash(ctx context.Context, tree string, head contract.GitSHA) (contract.GitSHA, error) {
	commit := head
	if current, err := run.tree(ctx, head); err != nil {
		return "", err
	} else if current != tree {
		if commit, err = run.w.commitTree(ctx, run.clone, run.job.Dev.Harvest.Author, tree, head, run.job.Spec.Integrate.Message); err != nil {
			return "", err
		}
	}
	_, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "update-ref", outRefOf(run.job.StageRunID), string(commit))
	return commit, err
}

// tree is the tree a commit of the clone holds.
func (run *integration) tree(ctx context.Context, commit contract.GitSHA) (string, error) {
	raw, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "rev-parse", "--verify", string(commit)+"^{tree}")
	return strings.TrimSpace(string(raw)), err
}

// push moves the remote's main to commit, then the live_path's main, and deletes the task's branch once both hold
// the change. A remote main that is no longer head refuses the push as a non-fast-forward: the landing starts over
// from a new fetch. A live_path that cannot follow (dirty, or main with commits the remote lacks) fails transient
// with the remote already landed; the retry finds the landing and finishes it.
func (run *integration) push(ctx context.Context, result contract.IntegrateResult, head contract.GitSHA) (contract.IntegrateResult, bool, error) {
	w := run.w
	main := "refs/heads/" + string(run.repo.MainBranch)
	commit := *result.Commit
	if commit != head {
		if _, err := runGitWithHelper(ctx, w.deps.GitFetchTimeout, run.clone, w.deps.GitCredentialHelper, "push",
			"--porcelain", "--", run.remote, string(commit)+":"+main); err != nil {
			now, lsErr := runGitWithHelper(ctx, w.deps.GitFetchTimeout, run.clone, w.deps.GitCredentialHelper,
				"ls-remote", "--", run.remote, main)
			if lsErr != nil {
				return result, false, transient("push", errors.Join(err, lsErr))
			}
			if fields := strings.Fields(string(now)); len(fields) > 0 && fields[0] != string(head) {
				return result, true, nil
			}
			return result, false, transient("push", err)
		}
	}
	if err := run.followLive(ctx, commit); err != nil {
		return result, false, err
	}
	run.deleteBranch(ctx)
	result.Status = contract.IntegrateStatusLanded
	return result, false, nil
}

// followLive fast-forwards the live_path's main, and its work tree, to commit, which the remote's main holds.
func (run *integration) followLive(ctx context.Context, commit contract.GitSHA) error {
	if _, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "push", "--porcelain", "--receive-pack="+receivePack,
		"--", run.live, string(commit)+":refs/heads/"+string(run.repo.MainBranch)); err != nil {
		return transient("live_path", err)
	}
	return nil
}

// deleteBranch removes the task's branch from the live_path while it still holds the commit that was delivered: a
// branch someone moved on is theirs, and a leftover branch never undoes a landing.
func (run *integration) deleteBranch(ctx context.Context) {
	spec := run.job.Spec.Integrate
	if spec.TaskBranch == nil || spec.TaskBranchCommit == nil {
		return
	}
	ref := "refs/heads/" + *spec.TaskBranch
	if _, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "push", "--porcelain",
		"--force-with-lease="+ref+":"+string(*spec.TaskBranchCommit), "--", run.live, ":"+ref); err != nil {
		slog.WarnContext(ctx, "worker_integrate_branch_kept", "stage_run_id", string(run.job.StageRunID), "error", err.Error())
	}
}

// rev is the commit a ref of the clone names.
func (run *integration) rev(ctx context.Context, ref string) (contract.GitSHA, error) {
	raw, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "rev-parse", "--verify", ref+"^{commit}")
	return contract.GitSHA(strings.TrimSpace(string(raw))), err
}

// conflictedPaths is the conflicted files merge-tree named, in byte order and each once.
func conflictedPaths(names []string) []contract.RelPath {
	paths := make([]contract.RelPath, 0, len(names))
	for _, name := range names {
		if name != "" {
			paths = append(paths, contract.RelPath(name))
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}
