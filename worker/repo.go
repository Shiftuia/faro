package worker

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// repoContractFile is a repo's own declaration, at its root.
const repoContractFile = "faro-contract.toml"

var (
	// errRepoContract marks a declaration that cannot be applied: the run it
	// belongs to ends as a protocol error.
	errRepoContract = errors.New("worker: invalid repo contract")
	// errFetchTimeout marks a fetch that outlived its own time limit.
	errFetchTimeout = errors.New("worker: git fetch timed out")
)

// tempRecord keeps, for every later reader of the run directory, where under the
// job's temp root Prepare put the run's temp directory: origin main may move.
type tempRecord struct {
	Root contract.RelPath `json:"root"`
}

// Pins are the commits one Prepare took, by repo id: its checkout and its repo
// contracts are read at them.
type Pins = map[contract.Key]contract.GitSHA

// RepoCheckout returns the Checkout of the read-only workspaces: a detached
// worktree of a repo's clone at the repo's pin, at the workspace itself for one
// repo and under it, by repo id, for several. It fetches nothing. timeout bounds
// every git call.
func RepoCheckout(timeout time.Duration) func(context.Context, contract.Job, Pins) error {
	c := &checkout{timeout: timeout}
	return c.run
}

type checkout struct {
	timeout time.Duration
	// attaching admits one worktree at a time: until it is repaired, one being
	// added looks broken to another repair.
	attaching sync.Mutex
}

func (c *checkout) run(ctx context.Context, job contract.Job, pins Pins) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain:
		if len(job.Repos) != 1 {
			return errors.New("worker: a ro-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], pins, workspace, run)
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
			if err := c.attach(ctx, repo, pins, target, run); err != nil {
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

// attach makes target a detached worktree of the repo at its pin, over whatever
// an earlier attempt left of one.
func (c *checkout) attach(
	ctx context.Context,
	repo contract.JobReposElem,
	pins Pins,
	target, run string,
) error {
	pin, err := pinOf(pins, repo)
	if err != nil {
		return err
	}
	commit := string(pin)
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

// link makes target a worktree of the clone and checks nothing out. What an
// earlier attempt left is kept only if it is reusable, and else made again. The
// clone is never pruned: that reaches registrations of worktrees that are not
// this run's.
func (c *checkout) link(ctx context.Context, clone, commit, target, run string) error {
	gitLink := filepath.Join(target, ".git")
	staging := filepath.Join(target, "faro-"+strings.ReplaceAll(run, "-", ""))
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("worker: earlier checkout: %w", err)
	}
	c.attaching.Lock()
	defer c.attaching.Unlock()
	git := func(args ...string) error {
		_, err := runGit(ctx, c.timeout, clone, args...)
		return err
	}
	registered, err := c.registrations(ctx, clone, target)
	if err != nil {
		return err
	}
	if reusable(target, registered) {
		return nil
	}
	// The link goes, never followed: it may name another worktree's registration.
	// So do the registrations of target, which is the run's own: a repair would
	// point the new link back at one of them.
	for _, stale := range append(registered, gitLink) {
		if err := os.RemoveAll(stale); err != nil {
			return fmt.Errorf("worker: earlier checkout: %w", err)
		}
	}
	// git adds a worktree only to an empty directory, and a workspace already
	// holds its owner: the worktree is made in a directory beside it and its link
	// moved up. Forced twice, git replaces what an attempt that died left
	// registered for that directory, locked if it died during the add.
	if err := git("worktree", "add", "--force", "--force", "--quiet", "--detach", "--no-checkout",
		staging, commit); err != nil {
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

// registrations are the directories in which the clone registers a worktree at
// target.
func (c *checkout) registrations(ctx context.Context, clone, target string) ([]string, error) {
	raw, err := runGit(ctx, c.timeout, clone, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	all := filepath.Join(resolve(clone, strings.TrimSuffix(string(raw), "\n")), "worktrees")
	entries, err := os.ReadDir(all)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("worker: worktrees: %w", err)
	}
	// git records real paths, so directories are compared, not their names.
	at, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("worker: worktree: %w", err)
	}
	var out []string
	for _, entry := range entries {
		registration := filepath.Join(all, entry.Name())
		back, err := os.ReadFile(filepath.Join(registration, "gitdir"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("worker: worktrees: %w", err)
		}
		link := resolve(registration, strings.TrimSuffix(string(back), "\n"))
		if filepath.Base(link) != ".git" {
			continue
		}
		// A worktree whose directory cannot be seen is not the one at target.
		if dir, err := os.Stat(filepath.Dir(link)); err == nil && os.SameFile(dir, at) {
			out = append(out, registration)
		}
	}
	return out, nil
}

// reusable reports a worktree that may be reset as it is: target's link names the
// one registration of target, and its HEAD is detached, so that no branch moves.
// Whatever cannot be read is not reusable.
func reusable(target string, registered []string) bool {
	if len(registered) != 1 {
		return false
	}
	gitLink := filepath.Join(target, ".git")
	// A symlink in the link's place is not followed.
	if info, err := os.Lstat(gitLink); err != nil || !info.Mode().IsRegular() {
		return false
	}
	raw, err := os.ReadFile(gitLink)
	if err != nil {
		return false
	}
	named, ok := strings.CutPrefix(strings.TrimSuffix(string(raw), "\n"), "gitdir: ")
	if !ok {
		return false
	}
	linked, err := os.Stat(resolve(target, named))
	if err != nil {
		return false
	}
	if own, err := os.Stat(registered[0]); err != nil || !os.SameFile(linked, own) {
		return false
	}
	head, err := os.ReadFile(filepath.Join(registered[0], "HEAD"))
	if err != nil {
		return false
	}
	// A detached HEAD holds an object id, an attached one the name of its branch.
	id := strings.TrimSuffix(string(head), "\n")
	_, err = hex.DecodeString(id)
	return err == nil && id != ""
}

// resolve reads a path git wrote, which may be relative to the directory of the
// file holding it.
func resolve(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// chooseTempRoot reads the declarations of an execute job's repos and records
// where the primary repo wants the run's temp directory. A vault checkout's
// declaration belongs to its delivery.
func (h *handling) chooseTempRoot(ctx context.Context, job contract.Job, pins Pins) error {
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
		declared, err := readRepoContract(ctx, h.w.deps.GitTimeout, repo, pins)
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

// readRepoContract reads a repo's declaration at its pin of origin main, never
// from a working tree, so that a task cannot loosen its own rules. A repo without
// one declares nothing and returns nil.
func readRepoContract(
	ctx context.Context,
	timeout time.Duration,
	repo contract.JobReposElem,
	pins Pins,
) (*contract.RepoContract, error) {
	pin, err := pinOf(pins, repo)
	if err != nil {
		return nil, err
	}
	commit := string(pin)
	entry, err := treeEntry(ctx, timeout, repo, commit, repoContractFile)
	if err != nil || entry == "" {
		return nil, err
	}
	invalid := func(why string) error {
		return fmt.Errorf("%w: repo %s: %s", errRepoContract, repo.RepoID, why)
	}
	meta, _, _ := strings.Cut(entry, "\t")
	// Mode, type, object and size.
	fields := strings.Fields(meta)
	if len(fields) != 4 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
		return nil, invalid("not a regular file")
	}
	// The size is checked first: reading a blob holds all of it in memory.
	size, err := strconv.Atoi(fields[3])
	if err != nil {
		return nil, fmt.Errorf("worker: git ls-tree: size of %s: %w", repoContractFile, err)
	}
	if size > decode.DefaultMaxMessageBytes {
		return nil, invalid("too large")
	}
	raw, err := runGit(ctx, timeout, string(repo.ClonePath), "cat-file", "blob", fields[2])
	if err != nil {
		return nil, err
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

// pinRepos fetches the main branch of each repo of a read-only workspace and then
// pins the commit it names. A vault checkout fetches as part of its delivery.
func (w *Worker) pinRepos(ctx context.Context, job contract.Job) (Pins, error) {
	pins := Pins{}
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorktree:
		return pins, nil
	default:
		return nil, errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
	for _, repo := range job.Repos {
		ref := "refs/remotes/origin/" + string(repo.MainBranch)
		if err := w.fetch(ctx, repo, "+refs/heads/"+string(repo.MainBranch)+":"+ref); err != nil {
			return nil, err
		}
		// show-ref takes a full ref name only, never a revision expression.
		raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "show-ref", "--verify", "--hash", ref)
		if err != nil {
			return nil, err
		}
		pins[repo.RepoID] = contract.GitSHA(strings.TrimSpace(string(raw)))
	}
	return pins, nil
}

// fetch updates one ref of the repo's clone from its origin. Fetches of one clone
// take turns, as two that move one ref can fail each other; the wait for a turn
// does not count against the fetch's time limit.
func (w *Worker) fetch(ctx context.Context, repo contract.JobReposElem, refspec string) error {
	unlock, err := w.fetchTurn(repo.ClonePath).lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	limited := ctx
	if w.deps.GitFetchTimeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, w.deps.GitFetchTimeout)
		defer cancel()
	}
	// An empty refmap keeps the clone's own fetch mappings from moving other refs.
	_, err = runGit(limited, 0, string(repo.ClonePath),
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--refmap=", "origin", refspec)
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: repo %s: %w", errFetchTimeout, repo.RepoID, err)
	}
	return err
}

// pinOf is the repo's pin. A repo without one is refused: nothing else may choose
// its commit.
func pinOf(pins Pins, repo contract.JobReposElem) (contract.GitSHA, error) {
	pin, ok := pins[repo.RepoID]
	if !ok || pin == "" {
		return "", errors.New("worker: no pin for repo " + string(repo.RepoID))
	}
	return pin, nil
}

// treeEntry is what the commit lists at name in the repo's root, a file with its
// size, and empty for nothing.
func treeEntry(
	ctx context.Context,
	timeout time.Duration,
	repo contract.JobReposElem,
	commit, name string,
) (string, error) {
	raw, err := runGit(ctx, timeout, string(repo.ClonePath), "ls-tree", "-z", "-l", "--full-tree", commit, "--", name)
	return string(raw), err
}

// runGit runs git in dir with no hooks, no prompt and none of the user's, the
// system's or the daemon's own git settings. A zero timeout leaves only ctx.
func runGit(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// Replacement refs would substitute other bytes under a commit. The upkeep a
	// fetch starts would prune registrations of worktrees that are not the run's.
	full := append([]string{
		"--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "gc.auto=0", "-c", "maintenance.auto=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	// Asked to end, git removes its lock files. A killed one leaves them, and a
	// ref's lock stops every later fetch.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// A git that does not end, or a child that outlives it, must not hold the call.
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("worker: git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
