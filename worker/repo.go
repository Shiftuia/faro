package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// repoContractFile is a repo's own declaration, at its root.
const repoContractFile = "faro-contract.toml"

// errRepoContract marks a declaration that cannot be applied: the run it belongs
// to ends as a protocol error.
var errRepoContract = errors.New("worker: invalid repo contract")

// tempRecord keeps, for every later reader of the run directory, where under the
// job's temp root Prepare put the run's temp directory: origin main may move.
type tempRecord struct {
	Root contract.RelPath `json:"root"`
}

// RepoCheckout returns the Checkout of the read-only workspaces: a detached
// worktree of a repo's clone at the origin main that clone has, at the workspace
// itself for one repo and under it, by repo id, for several. It fetches nothing.
// timeout bounds every git call.
func RepoCheckout(timeout time.Duration) func(context.Context, contract.Job) error {
	c := &checkout{timeout: timeout}
	return c.run
}

type checkout struct {
	timeout time.Duration
	// attaching admits one worktree at a time: until it is repaired, one being
	// added looks stale to a prune and broken to another repair.
	attaching sync.Mutex
}

func (c *checkout) run(ctx context.Context, job contract.Job) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain:
		if len(job.Repos) != 1 {
			return errors.New("worker: a ro-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], workspace, run)
	case contract.WorkspaceKindRoMainSet:
		for _, repo := range job.Repos {
			name := string(repo.RepoID)
			if name != filepath.Base(name) || !filepath.IsLocal(name) || name == "." || name == ownerFile {
				return errors.New("worker: repo id " + name + " cannot name a directory")
			}
			target := filepath.Join(workspace, name)
			if err := ownDirs(workspace, target); err != nil {
				return err
			}
			if err := c.attach(ctx, repo, target, run); err != nil {
				return err
			}
		}
		return nil
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorktree:
		return errors.New("worker: no repo checkout is built for a " + string(job.WorkspaceKind) + " workspace")
	default:
		return errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// attach makes target a detached worktree of the repo at its origin main, over
// whatever an earlier attempt left of one.
func (c *checkout) attach(ctx context.Context, repo contract.JobReposElem, target, run string) error {
	commit, err := originMain(ctx, c.timeout, repo)
	if err != nil {
		return err
	}
	marker, err := treeEntry(ctx, c.timeout, repo, commit, ownerFile)
	if err != nil {
		return err
	}
	if marker != "" {
		return errors.New("worker: repo " + string(repo.RepoID) + " tracks " + ownerFile)
	}
	if err := c.link(ctx, string(repo.ClonePath), commit, target, run); err != nil {
		return err
	}
	if _, err := runGit(ctx, c.timeout, target, "reset", "--quiet", "--hard", commit); err != nil {
		return err
	}
	_, err = runGit(ctx, c.timeout, target, "clean", "--quiet", "-ffdx", "-e", "/"+ownerFile)
	return err
}

// link registers target as a worktree of the clone, with nothing checked out yet.
// git adds a worktree only to an empty directory, and a workspace already holds
// its owner: the worktree is made in a directory beside it and its link moved up.
func (c *checkout) link(ctx context.Context, clone, commit, target, run string) error {
	gitLink := filepath.Join(target, ".git")
	staging := filepath.Join(target, "faro-"+strings.ReplaceAll(run, "-", ""))
	if err := errors.Join(os.RemoveAll(gitLink), os.RemoveAll(staging)); err != nil {
		return fmt.Errorf("worker: earlier checkout: %w", err)
	}
	c.attaching.Lock()
	defer c.attaching.Unlock()
	git := func(args ...string) error {
		_, err := runGit(ctx, c.timeout, clone, args...)
		return err
	}
	if err := git("worktree", "prune"); err != nil {
		return err
	}
	if err := git("worktree", "add", "--quiet", "--detach", "--no-checkout", staging, commit); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(staging, ".git"), gitLink); err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	if err := os.Remove(staging); err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	return git("worktree", "repair", target)
}

// chooseTempRoot reads the declarations of an execute job's repos and records
// where the primary repo wants the run's temp directory. A vault checkout's
// declaration belongs to its delivery.
func (h *handling) chooseTempRoot(ctx context.Context, job contract.Job) error {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorktree:
		return nil
	default:
		return errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
	record := tempRecord{Root: "."}
	chosen := false
	// Every declaration is checked, whichever of them is applied.
	for _, repo := range job.Repos {
		declared, err := readRepoContract(ctx, h.w.deps.GitTimeout, repo)
		if err != nil {
			return err
		}
		if !chosen && repo.Kind == contract.RepoKindPrimary && declared != nil && declared.TempRoot != nil {
			record.Root, chosen = *declared.TempRoot, true
		}
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), tempFile), record)
}

// tempRoot is the directory the run's temp directory is made in: the job's temp
// root, or what Prepare recorded under it.
func tempRoot(job contract.Job) (string, error) {
	base := string(job.Paths.TempRoot)
	if own, err := hasRunDir(job); err != nil || !own {
		return base, err
	}
	var record tempRecord
	found, err := readJSON(filepath.Join(string(job.Paths.RunDir), tempFile), &record)
	if err != nil || !found {
		return base, err
	}
	// The payload can write its run directory, so the record is checked again.
	if !filepath.IsLocal(string(record.Root)) {
		return "", errors.New("worker: the temp root of run " + string(job.StageRunID) + " leaves " + base)
	}
	return filepath.Join(base, string(record.Root)), nil
}

// readRepoContract reads a repo's declaration from its origin main, never from a
// working tree, so that a task cannot loosen its own rules. A repo without one
// declares nothing and returns nil.
func readRepoContract(
	ctx context.Context,
	timeout time.Duration,
	repo contract.JobReposElem,
) (*contract.RepoContract, error) {
	commit, err := originMain(ctx, timeout, repo)
	if err != nil {
		return nil, err
	}
	entry, err := treeEntry(ctx, timeout, repo, commit, repoContractFile)
	if err != nil || entry == "" {
		return nil, err
	}
	invalid := func(why string) error {
		return fmt.Errorf("%w: repo %s: %s", errRepoContract, repo.RepoID, why)
	}
	if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
		return nil, invalid("not a regular file")
	}
	raw, err := runGit(ctx, timeout, string(repo.ClonePath), "cat-file", "blob", commit+":"+repoContractFile)
	if err != nil {
		return nil, err
	}
	if len(raw) > decode.DefaultMaxMessageBytes {
		return nil, invalid("too large")
	}
	var table map[string]any
	if _, err := toml.Decode(string(raw), &table); err != nil {
		return nil, invalid(err.Error())
	}
	if !plainTOML(table) {
		return nil, invalid("holds a value that is not a string, an array or a table")
	}
	// TOML has no null: an omitted nullable member is one.
	for _, member := range []string{"temp_root", "vault"} {
		if _, ok := table[member]; !ok {
			table[member] = nil
		}
	}
	document, err := encode(table)
	if err != nil {
		return nil, err
	}
	declared, err := decodeAs[contract.RepoContract]("faro/repo-contract.v1", document)
	if err != nil {
		return nil, invalid(err.Error())
	}
	if declared.RepoID != repo.RepoID {
		return nil, invalid("declares repo id " + string(declared.RepoID))
	}
	if declared.TempRoot != nil && !filepath.IsLocal(string(*declared.TempRoot)) {
		return nil, invalid("temp_root leaves the temp root")
	}
	return &declared, nil
}

// plainTOML reports a value made only of what a repo contract holds. A date, say,
// would otherwise reach the schema as a string.
func plainTOML(value any) bool {
	notPlain := func(item any) bool { return !plainTOML(item) }
	switch v := value.(type) {
	case string:
		return true
	case []any:
		return !slices.ContainsFunc(v, notPlain)
	case []map[string]any:
		return !slices.ContainsFunc(v, func(item map[string]any) bool { return notPlain(item) })
	case map[string]any:
		for _, item := range v {
			if notPlain(item) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// originMain is the commit of the main branch the repo's clone last got from its
// origin.
func originMain(ctx context.Context, timeout time.Duration, repo contract.JobReposElem) (string, error) {
	// show-ref takes a full ref name only, never a revision expression.
	raw, err := runGit(ctx, timeout, string(repo.ClonePath),
		"show-ref", "--verify", "--hash", "refs/remotes/origin/"+string(repo.MainBranch))
	return strings.TrimSpace(string(raw)), err
}

// treeEntry is what the commit holds at name in the repo's root, empty for
// nothing.
func treeEntry(
	ctx context.Context,
	timeout time.Duration,
	repo contract.JobReposElem,
	commit, name string,
) (string, error) {
	raw, err := runGit(ctx, timeout, string(repo.ClonePath), "ls-tree", "-z", "--full-tree", commit, "--", name)
	return string(raw), err
}

// runGit runs git in dir with no hooks and none of the user's, the system's or the
// daemon's own git settings. A zero timeout leaves only ctx.
func runGit(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// Replacement refs would substitute other bytes under a commit.
	full := append([]string{"--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	// A child that outlives a killed git must not hold the call.
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("worker: git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
