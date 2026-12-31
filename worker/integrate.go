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

// execIntegrate lands the changes of the job's batch members, one squash commit each, on the main branch of the repo's
// declared remote, then moves the live_path's main to the last, and writes what it found: result.json a
// faro/result.integrate.v5 value with routing_key = the run's own status (an unchecked one with the merged tip as its
// output), or exit.json a typed failure. No CLI process and no container runs for this job: it lands only a tree a
// check passed.
func (w *Worker) execIntegrate(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	end := func(class contract.FailureClass, detail, keyword, reason string) error {
		out.Failure = failure(class, detail, reason, nil)
		// The step is the run's reason, as for a harvest (task 1596): the journal alone left task 3051's failure blank.
		out.Failure.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: keyword}}
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	spec := job.Spec.Integrate
	if len(job.Repos) != 1 || job.Dev == nil || job.Dev.Base == nil || job.Repos[0].Checkout == nil ||
		job.Repos[0].Checkout.DiffBase == nil || job.Repos[0].LivePath == nil || spec == nil || len(spec.Members) == 0 ||
		spec.Members[0].StageRunID != job.StageRunID {
		return end(contract.FailureClassProtocolError, "integrate", "integrate", "the integrate job is incomplete")
	}
	result := skippedResult(job)
	// landed is the tree the run landed or left unchecked, nil for none.
	var landed *contract.GitSHA
	// A repo contract that opts out of integrating ends the run skipped (Prepare read it from the main branch).
	if opted := spec.OptedOut; opted == nil || !*opted {
		var err error
		if result, landed, err = w.integrate(ctx, job); err != nil {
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
		Schema: contract.OutputContractFaroResultIntegrateV5, RoutingKey: contract.StageOutcome(result.Status),
		Body: contract.EventPayloadStageRunEndedResultBody(body), TreeSHA: landed,
	}
	if result.Status == contract.IntegrateStatusUnchecked {
		// The merged tip is the next check's checkout: recorded like an implement's output, on the main it was built on.
		stored.Output = &contract.StageOutput{RepoID: job.Repos[0].RepoID, Base: result.Main, Commit: *result.Tip,
			Ref: outRefOf(job.StageRunID)}
	}
	if err := writeJSON(filepath.Join(runDir, resultFile), stored); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), out)
}

// integration is one integrate run's landing: its batch members' changes squashed one after another onto the remote's
// main and, when the last tree is a tree a check passed, pushed to the remote fast-forward only and then
// fast-forwarded into the live_path.
type integration struct {
	w       *Worker
	job     contract.Job
	repo    contract.JobReposElem
	clone   string
	remote  string
	live    string
	mainRef string
	// landed is the tree the run landed or left unchecked, nil for none.
	landed *contract.GitSHA
}

// skippedResult is the result of a run that integrates nothing, every member skipped.
func skippedResult(job contract.Job) contract.IntegrateResult {
	result := contract.IntegrateResult{Status: contract.IntegrateStatusSkipped, Main: *job.Dev.Base, Attempts: 1,
		Paths: []contract.RelPath{}, Members: memberVerdicts(job.Spec.Integrate.Members)}
	for i := range result.Members {
		result.Members[i].Status = contract.IntegrateMemberStatusSkipped
	}
	return result
}

// memberVerdicts is one verdict per member, in fold order, with no status yet.
func memberVerdicts(members []contract.IntegrateMemberSpec) []contract.IntegrateMember {
	out := make([]contract.IntegrateMember, len(members))
	for i, m := range members {
		out[i] = contract.IntegrateMember{StageRunID: m.StageRunID, TaskID: m.TaskID, TaskSeq: m.TaskSeq, Paths: []contract.RelPath{}}
	}
	return out
}

// integrate runs the landing, starting over from a new fetch each time main moves before the push.
func (w *Worker) integrate(ctx context.Context, job contract.Job) (contract.IntegrateResult, *contract.GitSHA, error) {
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
			return result, run.landed, err
		}
	}
	return contract.IntegrateResult{}, nil, &integrateFailure{class: contract.FailureClassTransient, detail: "main kept moving",
		cause: errors.New("main moved on every attempt")}
}

// transient is a failure of the live_path or the clone that a later run may not meet again.
func transient(detail string, err error) error {
	return &integrateFailure{class: contract.FailureClassTransient, detail: detail, cause: err}
}

// attempt is one landing from one fetch of main; moved reports that main moved before the push, so none was made.
func (run *integration) attempt(ctx context.Context, n int) (result contract.IntegrateResult, moved bool, err error) {
	members := run.job.Spec.Integrate.Members
	result = contract.IntegrateResult{Attempts: n, Paths: []contract.RelPath{}, Members: memberVerdicts(members)}
	main := string(run.repo.MainBranch)
	// The remote's main is the base, the same fetch (credential helper, time limit, clone lock) every run makes.
	if err := run.w.fetch(ctx, run.repo, run.remote, "+refs/heads/"+main+":"+run.mainRef); err != nil {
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
	checked := make(map[string]bool, len(members))
	for _, m := range members {
		tree, err := run.tree(ctx, m.CheckedCommit)
		if err != nil {
			return result, false, atStep("checked tree", err)
		}
		checked[tree] = true
	}
	prior, err := run.landedMembers(ctx, head, result.Members)
	if err != nil {
		return result, false, atStep("landed scan", err)
	}
	// Each change is checked as part of the chain, so only the chain's end has to be a checked tree.
	if prior.commit != "" && !slices.ContainsFunc(prior.trees, func(tree string) bool { return checked[tree] }) {
		return result, false, transient("landed commit", errors.New("main's landing of the task is not a tree a check passed"))
	}
	if prior.commit != "" {
		if result.Main, err = run.rev(ctx, string(prior.first)+"^"); err != nil {
			return result, false, atStep("landed commit", err)
		}
	}
	tip, err := run.fold(ctx, head, result.Members)
	if err != nil {
		return result, false, err
	}
	// Only a tree a check passed lands; a main that moved since, or a batch no check saw, gives another tree, which a
	// check stage checks first.
	tree, err := run.tree(ctx, tip)
	if err != nil {
		return result, false, atStep("tip tree", err)
	}
	// A landing main already holds, with nothing left to add, is finished as it stands: only the live_path catches up.
	finished := prior.commit != "" && tip == head
	land := finished || checked[tree]
	if land {
		if tip != head {
			if moved, err := run.push(ctx, tip, head); err != nil || moved {
				return result, moved, err
			}
		}
		target := tip
		if finished {
			target = prior.commit
		}
		if err := run.followLive(ctx, target); err != nil {
			return result, false, err
		}
	}
	if err := run.conclude(ctx, &result, tip, head, land); err != nil {
		return result, false, atStep("out ref", err)
	}
	if finished {
		// Main may have moved past the landing: the tree recorded is the checked one it holds.
		for _, held := range prior.trees {
			if checked[held] {
				tree = held
			}
		}
	}
	if result.Tip != nil {
		run.landed = ptrTo(contract.GitSHA(tree))
	}
	return result, false, nil
}

// fold puts each member that main does not hold yet on the chain from head, one squash commit each, and returns the
// chain's end. A change that does not apply on main itself ends its member conflict; one that applies on main but not
// beside a batch-mate is deferred to a later batch.
func (run *integration) fold(ctx context.Context, head contract.GitSHA, verdicts []contract.IntegrateMember) (contract.GitSHA, error) {
	tip := head
	for i, m := range run.job.Spec.Integrate.Members {
		v := &verdicts[i]
		if v.Status == contract.IntegrateMemberStatusLanded {
			continue
		}
		// A conflict lists its paths; the clean merge's tree is built in the clone's object store.
		tree, conflicted, err := run.w.mergeChange(ctx, run.clone, tip, m.Commit)
		if err != nil {
			return "", atStep("merge", err)
		}
		if len(conflicted) > 0 && tip != head {
			if _, conflicted, err = run.w.mergeChange(ctx, run.clone, head, m.Commit); err != nil {
				return "", atStep("merge", err)
			}
			if len(conflicted) == 0 {
				v.Status = contract.IntegrateMemberStatusDeferred
				continue
			}
		}
		if len(conflicted) > 0 {
			v.Status, v.Paths = contract.IntegrateMemberStatusConflict, conflictedPaths(conflicted)
			if run.protectedConflict(m, v.Paths) {
				v.Status = contract.IntegrateMemberStatusConflictProtected
			}
			continue
		}
		if tip, err = run.squash(ctx, tree, tip, m.Message); err != nil {
			return "", atStep("squash", err)
		}
		v.Status, v.Commit = contract.IntegrateMemberStatusUnchecked, ptrTo(tip)
	}
	return tip, nil
}

// conclude gives every member its final status and out ref, deletes the branches of those that landed, and states the
// run's own verdict, the first member's, at the top of the result.
func (run *integration) conclude(
	ctx context.Context, result *contract.IntegrateResult, tip, head contract.GitSHA, landed bool,
) error {
	for i, m := range run.job.Spec.Integrate.Members {
		v := &result.Members[i]
		if landed && v.Status == contract.IntegrateMemberStatusUnchecked {
			v.Status = contract.IntegrateMemberStatusLanded
		}
		// The next check reads the tip and a returned implement run main's head from Faro's clone; this run's live ref
		// is deleted when it ends, so each member's out ref (kept until its task closes) holds its commit.
		var keep contract.GitSHA
		switch v.Status {
		case contract.IntegrateMemberStatusLanded:
			v.CheckedBy = ptrTo(m.CheckedBy)
			run.deleteBranch(ctx, m)
		case contract.IntegrateMemberStatusUnchecked:
			keep = tip
		case contract.IntegrateMemberStatusConflict, contract.IntegrateMemberStatusConflictProtected:
			keep = head
		case contract.IntegrateMemberStatusDeferred, contract.IntegrateMemberStatusSkipped:
			// Nothing reads a commit of theirs: a deferred member folds again in a later batch.
		}
		if keep != "" {
			ref := outRefOf(m.StageRunID)
			if _, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "update-ref", ref, string(keep)); err != nil {
				return err
			}
			v.OutRef = &ref
		}
		if v.Status == contract.IntegrateMemberStatusLanded || v.Status == contract.IntegrateMemberStatusUnchecked {
			result.Tip = ptrTo(tip)
		}
	}
	own := result.Members[0]
	result.Status, result.Commit, result.Paths = contract.IntegrateStatus(own.Status), own.Commit, own.Paths
	result.CheckedBy = own.CheckedBy
	return nil
}

// protectedConflict reports whether the member's declaration routes conflict_protected and one of paths is a path the
// returned run may not edit: the rule Prepare's rebase refuses a conflicted path by, so a conflict ends where its
// markers can be resolved.
func (run *integration) protectedConflict(m contract.IntegrateMemberSpec, paths []contract.RelPath) bool {
	if m.ConflictProtected == nil || !*m.ConflictProtected {
		return false
	}
	return slices.ContainsFunc(paths, func(p contract.RelPath) bool {
		return harvest.Protects(run.job.Dev.Protected, run.job.Dev.ProtectedExact, string(p))
	})
}

// priorLanding is what main already holds of the batch: the newest and oldest member commits found, and the trees of
// main from its head down to the newest one.
type priorLanding struct {
	commit, first contract.GitSHA
	trees         []string
}

// landedMembers marks each member whose landing main holds since its change left it: an earlier run of this batch
// pushed it and died before it ended. A landing is known by the message it writes. shortcut: the newest integrateScan
// commits only, a longer history is landed again.
func (run *integration) landedMembers(
	ctx context.Context, head contract.GitSHA, verdicts []contract.IntegrateMember,
) (priorLanding, error) {
	var found priorLanding
	for i, m := range run.job.Spec.Integrate.Members {
		raw, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "log", "--first-parent", "-z", "--format=%H%n%T%n%B",
			"--max-count="+strconv.Itoa(integrateScan), string(m.Commit)+".."+string(head))
		if err != nil {
			return found, err
		}
		want := strings.TrimRight(m.Message, "\n")
		var trees []string
		for record := range strings.SplitSeq(string(raw), "\x00") {
			sha, rest, _ := strings.Cut(strings.TrimLeft(record, "\n"), "\n")
			tree, message, _ := strings.Cut(rest, "\n")
			if sha == "" {
				continue
			}
			trees = append(trees, tree)
			if strings.TrimRight(message, "\n") != want {
				continue
			}
			verdicts[i].Status, verdicts[i].Commit = contract.IntegrateMemberStatusLanded, ptrTo(contract.GitSHA(sha))
			// The member whose commit is nearest main's head was pushed last.
			if found.commit == "" || len(trees) < len(found.trees) {
				found.commit, found.trees = contract.GitSHA(sha), trees
			}
			if found.first == "" {
				found.first = contract.GitSHA(sha)
			}
			break
		}
	}
	return found, nil
}

// squash is tree as one commit on parent with message; a tree parent already holds is no commit at all.
func (run *integration) squash(ctx context.Context, tree string, parent contract.GitSHA, message string) (contract.GitSHA, error) {
	current, err := run.tree(ctx, parent)
	if err != nil || current == tree {
		return parent, err
	}
	return run.w.commitTree(ctx, run.clone, run.job.Dev.Harvest.Author, tree, parent, message)
}

// tree is the tree a commit of the clone holds.
func (run *integration) tree(ctx context.Context, commit contract.GitSHA) (string, error) {
	raw, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "rev-parse", "--verify", string(commit)+"^{tree}")
	return strings.TrimSpace(string(raw)), err
}

// push moves the remote's main from head to commit. A remote main that is no longer head refuses the push as a
// non-fast-forward, reported moved: the landing starts over from a new fetch.
func (run *integration) push(ctx context.Context, commit, head contract.GitSHA) (moved bool, err error) {
	w := run.w
	main := "refs/heads/" + string(run.repo.MainBranch)
	if _, err := runGitWithHelper(ctx, w.deps.GitFetchTimeout, run.clone, w.deps.GitCredentialHelper, "push",
		"--porcelain", "--", run.remote, string(commit)+":"+main); err != nil {
		now, lsErr := runGitWithHelper(ctx, w.deps.GitFetchTimeout, run.clone, w.deps.GitCredentialHelper,
			"ls-remote", "--", run.remote, main)
		if lsErr != nil {
			return false, transient("push", errors.Join(err, lsErr))
		}
		if fields := strings.Fields(string(now)); len(fields) > 0 && fields[0] != string(head) {
			return true, nil
		}
		return false, transient("push", err)
	}
	return false, nil
}

// followLive fast-forwards the live_path's main, and its work tree, to commit, which the remote's main holds. A
// live_path that cannot follow (dirty, or main with commits the remote lacks) fails transient with the remote already
// landed; the retry finds the landing and finishes it.
func (run *integration) followLive(ctx context.Context, commit contract.GitSHA) error {
	if _, err := runGit(ctx, run.w.deps.GitTimeout, run.clone, "push", "--porcelain", "--receive-pack="+receivePack,
		"--", run.live, string(commit)+":refs/heads/"+string(run.repo.MainBranch)); err != nil {
		return transient("live_path", err)
	}
	return nil
}

// deleteBranch removes a member's task branch from the live_path while it still holds the commit that was delivered: a
// branch someone moved on is theirs, and a leftover branch never undoes a landing.
func (run *integration) deleteBranch(ctx context.Context, spec contract.IntegrateMemberSpec) {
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

func ptrTo[T any](v T) *T { return &v }
