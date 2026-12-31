package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
	"github.com/Shiftuia/faro/worker/checkresult"
	"github.com/Shiftuia/faro/worker/prepare"
)

const (
	// openspecChanges is where an OpenSpec change lives in a repo; its archive folder is never recorded.
	openspecChanges = "openspec/changes"
	openspecArchive = openspecChanges + "/archive"
)

// checkLogFile is the check's capped combined stdout and stderr (run-isolation: "Check output and
// time").
const checkLogFile = "check.log"

// Sandbox isolates a check stage's one command inside its own fresh container (run-isolation:
// "One container per check run"): one call does its whole lifecycle, create through removal,
// whatever its command does. An error is the sandbox failing, never a verdict of the command: one wrapping
// gitx.ErrKilled ends the run transient, prepare.ErrToolchainMissing toolchain_missing, any other spawn_error.
type Sandbox interface {
	RunCommand(ctx context.Context, spec CommandSpec) (CommandResult, error)
}

// CommandSpec is the one command a Sandbox runs for Job, its combined stdout and stderr written
// to Output as they arrive, never withheld to apply any cap: the caller does that.
type CommandSpec struct {
	Job    contract.Job
	Output io.Writer
}

// CommandResult is what RunCommand's one command left: an exit code, the signal that ended it, or
// a timeout past job.Spec.Check.TimeoutS, at most one of the first two ever set.
type CommandResult struct {
	ExitCode *int64
	Signal   *string
	TimedOut bool
}

// execCheck runs job's check inside its own container and writes what it found: result.json a
// faro/result.check.v1 value with routing_key = status, or exit.json a typed failure. Neither
// file holds an invocation: no CLI process runs for this job (run-isolation: "One container per
// check run"). The run archives the built OpenSpec changes its commit adds first, so the tree it checks is the tree
// that lands (task 48775); an archived tree is the run's output and its result's commit.
func (w *Worker) execCheck(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	end := func(class contract.FailureClass, detail, reason string) error {
		out.Failure = failure(class, detail, reason, nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	interrupted := func() error {
		out.Interrupted = true
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	if job.Spec.Check == nil || job.Dev == nil || len(job.Repos) != 1 || job.Repos[0].Checkout == nil ||
		job.Spec.Check.TimeoutS == nil || job.Spec.Check.OutputBytes == nil {
		return end(contract.FailureClassProtocolError, "check", "the check job is incomplete")
	}
	if w.deps.Sandbox == nil {
		return end(contract.FailureClassSpawnError, "sandbox", "no sandbox runs a check on this host")
	}
	ran, err := w.runChecked(ctx, job)
	if err != nil {
		if ctx.Err() != nil {
			return interrupted()
		}
		// Before the sandbox's own errors: making a node's workspace self-contained is a git step too.
		if errors.Is(err, gitx.ErrKilled) {
			return end(contract.FailureClassTransient, string(job.StageRunID), err.Error())
		}
		var step *integrateFailure
		if errors.As(err, &step) {
			return end(step.class, step.detail, err.Error())
		}
		class := contract.FailureClassSpawnError
		// A node the toolchain's read-only sources are missing on is no transient spawn failure.
		if errors.Is(err, prepare.ErrToolchainMissing) {
			class = contract.FailureClassToolchainMissing
		}
		slog.WarnContext(ctx, "worker_check_sandbox_failed", "stage_run_id", string(job.StageRunID), "class", string(class), "error", err.Error())
		return end(class, "sandbox", err.Error())
	}
	v := ran.verdict
	result := checkresult.Result(withArgv(job, v.argv), v.result.ExitCode, v.result.Signal, v.result.TimedOut,
		v.writer.Len(), v.writer.Truncated(), v.writer.Tail(ran.leftOpen))
	result.Commit = ran.checked
	body, err := checkresult.Body(result)
	if err != nil {
		return err
	}
	stored := contract.EventPayloadStageRunEndedResult{
		Schema: contract.OutputContractFaroResultCheckV1, RoutingKey: contract.StageOutcome(result.Status), Body: body,
	}
	stored.Output, err = w.checkOutput(ctx, job, ran)
	if err == nil {
		stored.TreeSHA, err = w.treeOf(ctx, string(job.Repos[0].ClonePath), ran.checked)
	}
	if err != nil {
		if ctx.Err() != nil {
			return interrupted()
		}
		if errors.Is(err, gitx.ErrKilled) {
			return end(contract.FailureClassTransient, string(job.StageRunID), err.Error())
		}
		var step *integrateFailure
		if errors.As(err, &step) {
			return end(step.class, step.detail, err.Error())
		}
		return end(contract.FailureClassProtocolError, "rebase", err.Error())
	}
	if err := writeJSON(filepath.Join(runDir, resultFile), stored); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), out)
}

// checkRan is what a check run left: the verdict of its last command, the commit it checked, whether that is an
// archived commit it recorded and the note naming each change left open.
type checkRan struct {
	verdict  commandVerdict
	checked  contract.GitSHA
	archived bool
	leftOpen string
}

// runChecked archives the built ones of the OpenSpec changes Prepare listed (those the checked commit adds over the
// main branch's pin), then runs the repo check on the archived tree. A failed archive ends the run with its own verdict
// in the check's place.
func (w *Worker) runChecked(ctx context.Context, job contract.Job) (checkRan, error) {
	checked := checkedCommit(job)
	ran := checkRan{checked: checked}
	ids, err := readArchiveList(string(job.Paths.RunDir))
	if err != nil {
		return ran, atStep("archive list", err)
	}
	var built []contract.Key
	built, ran.leftOpen, err = splitBuilt(string(job.Paths.Workspace), ids)
	if err != nil {
		return ran, atStep("archive list", err)
	}
	for _, id := range built {
		// On the host whatever the check's placement: a node's workspace is a copy that is never brought back.
		host := job
		host.Placement = nil
		if ran.verdict, err = w.runArgv(ctx, host, []string{"openspec", "archive", string(id), "-y"}); err != nil || !ran.verdict.passed() {
			return ran, err
		}
	}
	if len(built) > 0 {
		if ran.checked, ran.archived, err = w.recordArchive(ctx, job, checked, built); err != nil {
			return ran, atStep("archive", err)
		}
	}
	ran.verdict, err = w.runArgv(ctx, job, job.Dev.CheckArgv)
	return ran, err
}

// treeOf is the hash of the tree a commit of clone holds, what a run's result records as tree_sha.
func (w *Worker) treeOf(ctx context.Context, clone string, commit contract.GitSHA) (*contract.GitSHA, error) {
	raw, err := runGit(ctx, w.deps.GitTimeout, clone, "rev-parse", "--verify", string(commit)+"^{tree}")
	if err != nil {
		return nil, atStep("tree", err)
	}
	return ptrTo(contract.GitSHA(strings.TrimSpace(string(raw)))), nil
}

// checkedCommit is the commit a check job's workspace holds: the checkout's, or the rebased one Prepare recorded.
func checkedCommit(job contract.Job) contract.GitSHA {
	if rebasing(job.Repos[0]) && job.Dev.Base != nil {
		return *job.Dev.Base
	}
	return job.Repos[0].Checkout.Commit
}

// checkOutput is what a check run records: the archived commit on the one it checked, or for a rebasing check the
// rebased commit on the main pin, else nothing.
func (w *Worker) checkOutput(ctx context.Context, job contract.Job, ran checkRan) (*contract.StageOutput, error) {
	repo := job.Repos[0]
	var out *contract.StageOutput
	if rebasing(repo) {
		var err error
		if out, err = w.rebasedOutput(ctx, job); err != nil {
			return nil, atStep("rebase", err)
		}
	}
	if ran.archived {
		if out == nil {
			out = &contract.StageOutput{RepoID: repo.RepoID, Base: checkedCommit(job), Ref: outRefOf(job.StageRunID)}
		}
		out.Commit = ran.checked
	}
	return out, nil
}

// changesToArchive is the OpenSpec changes commit adds or edits over the main branch's pin, by id, in byte order: the
// ones `openspec archive` turns into specs. A name that cannot be an argument is no change. Prepare calls it and
// publishes the list, so the run itself needs no git before its first container.
func (w *Worker) changesToArchive(ctx context.Context, repo contract.JobReposElem, pin, commit contract.GitSHA) ([]contract.Key, error) {
	raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "diff", "--no-renames", "--name-only", "-z",
		"--diff-filter=AM", string(pin)+"..."+string(commit), "--", openspecChanges)
	if err != nil {
		return nil, err
	}
	ids := []contract.Key{}
	for path := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		rest, ok := strings.CutPrefix(path, openspecChanges+"/")
		id, _, nested := strings.Cut(rest, "/")
		if !ok || !nested || id == "archive" || !argumentSafe(id) || slices.Contains(ids, contract.Key(id)) {
			continue
		}
		ids = append(ids, contract.Key(id))
	}
	slices.Sort(ids)
	return ids, nil
}

// readArchiveList is the changes Prepare published for the run to archive; no file means none, and every id is
// checked again as the argument it becomes.
func readArchiveList(runDir string) ([]contract.Key, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, archiveFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []contract.Key
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !argumentSafe(string(id)) {
			return nil, errors.New("worker: archive list names " + strconv.Quote(string(id)))
		}
	}
	return ids, nil
}

// argumentSafe reports a change id that is a plain key and cannot read as an option (a byte loop, INV-2).
func argumentSafe(id string) bool {
	if id == "" || len(id) > 64 || id[0] == '-' {
		return false
	}
	for i := range len(id) {
		if id[i] <= 0x20 || id[i] == 0x7f {
			return false
		}
	}
	return true
}

// recordArchive is the workspace after archiving (the changes archive folder aside) as one commit on base, held by the
// run's out ref; the folder leaves the workspace too, so the check runs on the tree that lands and a repo check that
// refuses that folder still passes. A tree equal to base's records nothing.
func (w *Worker) recordArchive(ctx context.Context, job contract.Job, base contract.GitSHA, ids []contract.Key) (contract.GitSHA, bool, error) {
	repo := job.Repos[0]
	// shortcut: a main that already tracks the archive folder keeps it in the landed tree but not in the checked one;
	// restore it from main if such a repo appears.
	if err := os.RemoveAll(filepath.Join(string(job.Paths.Workspace), filepath.FromSlash(openspecArchive))); err != nil {
		return "", false, err
	}
	scratch := filepath.Join(string(job.Paths.RunDir), "snapshot")
	if err := os.RemoveAll(scratch); err != nil {
		return "", false, err
	}
	tree, err := harvest.Snapshot(ctx, harvest.Request{Clone: string(repo.ClonePath), Workspace: string(job.Paths.Workspace),
		Scratch: scratch, Base: base, GitTimeout: w.deps.GitTimeout}, openspecArchive)
	if err != nil {
		return "", false, err
	}
	current, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "rev-parse", "--verify", string(base)+"^{tree}")
	if err != nil || strings.TrimSpace(string(current)) == string(tree) {
		return base, false, err
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = string(id)
	}
	commit, err := w.commitTree(ctx, string(repo.ClonePath), job.Dev.Harvest.Author, string(tree), base, "Archive OpenSpec changes: "+strings.Join(names, ", "))
	if err != nil {
		return "", false, err
	}
	_, err = runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "update-ref", outRefOf(job.StageRunID), string(commit))
	return commit, true, err
}

// commandVerdict is one sandboxed command's end, with the capped output it left.
type commandVerdict struct {
	argv   []string
	result CommandResult
	writer *checkresult.Writer
}

func (v commandVerdict) passed() bool {
	return v.result.ExitCode != nil && *v.result.ExitCode == 0 && v.result.Signal == nil && !v.result.TimedOut
}

// withArgv is job as a check job whose command is argv: what the Sandbox runs and the result reports.
func withArgv(job contract.Job, argv []string) contract.Job {
	dev := *job.Dev
	dev.CheckArgv = argv
	job.Dev = &dev
	return job
}

// freshScratch empties a disk-backed /scratch so each container of a run starts as a lone check's does, not on the
// files an earlier command left.
func freshScratch(job contract.Job) error {
	if job.Dev == nil || job.Dev.Launch == nil || job.Dev.Launch.ScratchDir == nil {
		return nil
	}
	dir := string(*job.Dev.Launch.ScratchDir)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Mkdir(dir, 0o700)
}

// runArgv runs argv once in a fresh container of the job's toolchain over the run's workspace, its capped output the
// run's check.log (the last command's, the one a verdict reports).
func (w *Worker) runArgv(ctx context.Context, job contract.Job, argv []string) (commandVerdict, error) {
	log, err := os.OpenFile(filepath.Join(string(job.Paths.RunDir), checkLogFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return commandVerdict{}, err
	}
	defer func() { _ = log.Close() }()
	capped := checkresult.NewWriter(log, *job.Spec.Check.OutputBytes)
	if err := freshScratch(job); err != nil {
		return commandVerdict{}, &integrateFailure{class: contract.FailureClassSpawnError, detail: "scratch", cause: err}
	}
	got, err := w.deps.Sandbox.RunCommand(ctx, CommandSpec{Job: withArgv(job, argv), Output: capped})
	return commandVerdict{argv: argv, result: got, writer: capped}, err
}
