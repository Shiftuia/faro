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

// checkoutRecord keeps, by repo id, the name of the registration Prepare made in
// the repo's clone: a retry removes that one and no other.
type checkoutRecord struct {
	Registrations map[contract.Key]string `json:"registrations"`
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
	// attaching admits one worktree at a time: git reads every registration of a
	// clone to add one, and can fail on one that another add has half written.
	attaching sync.Mutex
}

func (c *checkout) run(ctx context.Context, job contract.Job, pins Pins) error {
	// A checkout discards what it finds at its paths, so they must be the run's.
	if err := ownsWorkspace(job); err != nil {
		return err
	}
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain:
		if len(job.Repos) != 1 {
			return errors.New("worker: a ro-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], pins, workspace, run, string(job.Paths.RunDir))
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
			if err := c.attach(ctx, repo, pins, target, run, string(job.Paths.RunDir)); err != nil {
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

// attach makes target a detached worktree of the repo at its pin. Nothing found
// at target is reused.
func (c *checkout) attach(
	ctx context.Context,
	repo contract.JobReposElem,
	pins Pins,
	target, run, runDir string,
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
	if err := c.add(ctx, repo, commit, target, run, runDir); err != nil {
		return err
	}
	_, err = runGit(ctx, c.timeout, target, "reset", "--quiet", "--hard", commit)
	return err
}

// add makes target a new worktree of the clone with nothing checked out. target
// is a path of this run alone: what an earlier call left in it is discarded,
// with the one registration that call recorded in the run directory. Every other
// registration stays, whatever paths it names, so git is never asked to prune or
// to repair, which reach all worktrees of a clone.
func (c *checkout) add(ctx context.Context, repo contract.JobReposElem, commit, target, run, runDir string) error {
	clone := string(repo.ClonePath)
	// git records real paths.
	at, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	// git adds a worktree only to an empty directory, and a workspace already
	// holds its owner: the worktree is made in a directory inside target and its
	// link moved up.
	staging := filepath.Join(at, "faro-stage-"+strings.ReplaceAll(run, "-", ""))
	c.attaching.Lock()
	defer c.attaching.Unlock()
	recordPath := filepath.Join(runDir, checkoutFile)
	record := checkoutRecord{}
	if _, err := readJSON(recordPath, &record); err != nil {
		return err
	}
	if name, ok := record.Registrations[repo.RepoID]; ok {
		// The payload can write its run directory, so the name is checked again.
		if name != filepath.Base(name) || !filepath.IsLocal(name) {
			return errors.New("worker: checkout record names " + name)
		}
		admin, err := c.adminDir(ctx, clone)
		if err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(admin, name)); err != nil {
			return fmt.Errorf("worker: earlier checkout: %w", err)
		}
		delete(record.Registrations, repo.RepoID)
		if err := writeJSON(recordPath, record); err != nil {
			return err
		}
	}
	if err := discard(at); err != nil {
		return err
	}
	// Without --force: a registration already naming staging is not Faro's to
	// replace, so the add fails closed.
	if _, err := runGit(ctx, c.timeout, clone,
		"worktree", "add", "--quiet", "--detach", "--no-checkout", staging, commit); err != nil {
		return err
	}
	raw, err := runGit(ctx, c.timeout, staging, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	registration := strings.TrimSuffix(string(raw), "\n")
	if record.Registrations == nil {
		record.Registrations = map[contract.Key]string{}
	}
	record.Registrations[repo.RepoID] = filepath.Base(registration)
	if err := writeJSON(recordPath, record); err != nil {
		return err
	}
	link := filepath.Join(at, ".git")
	if err := os.Rename(filepath.Join(staging, ".git"), link); err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	// The registration still names the link's old place. Only it is rewritten.
	if err := writeFile(filepath.Join(registration, "gitdir"), []byte(link+"\n")); err != nil {
		return err
	}
	if err := os.Remove(staging); err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	return nil
}

// adminDir is the directory in which the clone keeps its worktree registrations.
func (c *checkout) adminDir(ctx context.Context, clone string) (string, error) {
	raw, err := runGit(ctx, c.timeout, clone, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(resolve(clone, strings.TrimSuffix(string(raw), "\n")), "worktrees"), nil
}

// discard empties a directory but for its owner marker. A link in it is removed,
// never followed.
func discard(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("worker: earlier checkout: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() == ownerFile {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("worker: earlier checkout: %w", err)
		}
	}
	return nil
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
		// The destination is this run's own ref: never symbolic, never shared, so a
		// fetch cannot move a branch of the clone.
		ref := "refs/faro/pin/" + string(job.StageRunID)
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
	// A new worktree's link is moved after git writes it, so it must be absolute.
	full := append([]string{
		"--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "worktree.useRelativePaths=false",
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
