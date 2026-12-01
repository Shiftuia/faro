package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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

// registrationOwnerFile is what Faro puts in a registration it made, naming the
// run.
const registrationOwnerFile = "faro-owner"

// pinNamespace holds the private pins of Prepares, one ref per run.
const pinNamespace = "refs/faro/pin/"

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

// RepoRemote is one configured repo's clone path and the remote declared for
// it (ADR 0031): Prepare fetches this URL directly and clones it when the
// path holds nothing yet, independent of whatever "origin" the clone's own
// git config happens to name.
type RepoRemote struct {
	ClonePath contract.AbsPath
	Remote    string
}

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
	// A name no earlier add used: a registration left by an interrupted add, or a
	// foreign one, may still name any older staging path.
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("worker: worktree: %w", err)
	}
	staging := filepath.Join(at, "faro-stage-"+strings.ReplaceAll(run, "-", "")+"-"+hex.EncodeToString(suffix))
	c.attaching.Lock()
	defer c.attaching.Unlock()
	recordPath := filepath.Join(runDir, checkoutFile)
	record := checkoutRecord{}
	if _, err := readJSON(recordPath, &record); err != nil {
		return err
	}
	if name, ok := record.Registrations[repo.RepoID]; ok {
		// The payload can write its run directory, so the name is checked again. A
		// dot names the whole registry.
		if name == "." || name != filepath.Base(name) || !filepath.IsLocal(name) {
			return errors.New("worker: checkout record names " + name)
		}
		admin, err := c.adminDir(ctx, clone)
		if err != nil {
			return err
		}
		// Git hands a removed registration's name to the next checkout, so a name
		// in the record proves nothing: only the marker Faro put in it does.
		owned, err := ownsRegistration(filepath.Join(admin, name), run)
		if err != nil {
			return err
		}
		if owned {
			if err := os.RemoveAll(filepath.Join(admin, name)); err != nil {
				return fmt.Errorf("worker: earlier checkout: %w", err)
			}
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
	// The marker comes first: a registration without it is never removed.
	if err := writeFile(filepath.Join(registration, registrationOwnerFile), []byte(run)); err != nil {
		return err
	}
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

// ownsRegistration reports a registration that holds the marker of this run. A
// missing or foreign one is not Faro's to remove.
func ownsRegistration(dir, run string) (bool, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: earlier checkout: %w", err)
	}
	if !info.IsDir() {
		return false, nil
	}
	marker := filepath.Join(dir, registrationOwnerFile)
	info, err = os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: earlier checkout: %w", err)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return false, fmt.Errorf("worker: earlier checkout: %w", err)
	}
	return string(raw) == run, nil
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
		// A caller that names no declared remote for this repo (every acceptance
		// fixture built before ADR 0031) keeps the old behavior exactly: fetch
		// "origin", the clone's own configured remote, and never provision one
		// from nothing. The daemon always names one for every configured repo.
		remote := w.deps.Repos[repo.RepoID].Remote
		if remote != "" {
			if err := w.ensureClone(ctx, repo, remote); err != nil {
				w.dropPins(ctx, job, pins)
				return nil, err
			}
		} else {
			remote = "origin"
		}
		ref := pinNamespace + string(job.StageRunID)
		// The destination must be absent: a ref already there may be symbolic, and a
		// fetch into it would move what it points at.
		if err := w.requireAbsent(ctx, repo, ref); err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		pins[repo.RepoID] = ""
		if err := w.fetch(ctx, repo, remote, "+refs/heads/"+string(repo.MainBranch)+":"+ref); err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		// show-ref takes a full ref name only, never a revision expression.
		raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "show-ref", "--verify", "--hash", ref)
		if err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		pins[repo.RepoID] = contract.GitSHA(strings.TrimSpace(string(raw)))
	}
	return pins, nil
}

// requireAbsent refuses a destination that exists in any form, a symbolic ref
// and a dangling one included.
func (w *Worker) requireAbsent(ctx context.Context, repo contract.JobReposElem, ref string) error {
	clone := string(repo.ClonePath)
	if _, err := runGit(ctx, w.deps.GitTimeout, clone, "symbolic-ref", "--quiet", ref); err == nil {
		return errors.New("worker: pin " + ref + " of repo " + string(repo.RepoID) + " is symbolic")
	}
	raw, err := runGit(ctx, w.deps.GitTimeout, clone, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		return errors.New("worker: pin " + ref + " of repo " + string(repo.RepoID) + " already exists")
	}
	return nil
}

// dropPins removes the pins this Prepare made, whatever became of the run's
// context: an ended one must not leave a ref behind. A pin it did not make, a
// refused symbolic one, is not in pins and stays.
func (w *Worker) dropPins(ctx context.Context, job contract.Job, pins Pins) {
	ctx = context.WithoutCancel(ctx)
	for _, repo := range job.Repos {
		if _, ok := pins[repo.RepoID]; !ok {
			continue
		}
		unlock, err := w.fetchTurn(repo.ClonePath).lock(ctx)
		if err != nil {
			continue
		}
		// --no-deref: the ref itself goes, never what it might point at.
		_, err = runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath),
			"update-ref", "--no-deref", "-d", pinNamespace+string(job.StageRunID))
		unlock()
		if err != nil {
			slog.WarnContext(ctx, "worker_pin_removal_failed", "repo_id", string(repo.RepoID), "error", err.Error())
		}
	}
}

// reconcilePins removes every pin a previous daemon left in the clones. Nothing
// fetches yet, and the previous daemon's fetches have ended with it.
func (w *Worker) reconcilePins(ctx context.Context) {
	for _, clone := range w.deps.Clones {
		raw, err := runGit(ctx, w.deps.GitTimeout, string(clone), "for-each-ref", "--format=%(refname)", pinNamespace)
		if err != nil {
			slog.WarnContext(ctx, "worker_pin_reconcile_failed", "clone", string(clone), "error", err.Error())
			continue
		}
		for ref := range strings.SplitSeq(string(raw), "\n") {
			if ref = strings.TrimSpace(ref); ref == "" {
				continue
			}
			if _, err := runGit(ctx, w.deps.GitTimeout, string(clone), "update-ref", "--no-deref", "-d", ref); err != nil {
				slog.WarnContext(ctx, "worker_pin_reconcile_failed", "ref", ref, "error", err.Error())
			}
		}
	}
}

// fetch updates one ref of the repo's clone from its declared remote, fetched
// directly by URL rather than through whatever "origin" the clone's own git
// config names (ADR 0031): the clone's existing refs and origin stay as they
// were. Fetches of one clone take turns, as two that move one ref can fail
// each other; the wait for a turn does not count against the fetch's time
// limit.
func (w *Worker) fetch(ctx context.Context, repo contract.JobReposElem, remote, refspec string) error {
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
	_, err = runGitWithHelper(limited, 0, string(repo.ClonePath), w.deps.GitCredentialHelper,
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-prune", "--no-prune-tags",
		"--no-write-fetch-head", "--refmap=", "--", remote, refspec)
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: repo %s: %w", errFetchTimeout, repo.RepoID, err)
	}
	return err
}

// ensureClone creates repo's configured clone from its declared remote when
// Prepare finds nothing at its path yet. The clone is staged under a
// run-unique name and moved into place only once complete, so a crash
// mid-clone never leaves a half-made directory at the configured path, and a
// retried Prepare that finds one already there clones nothing again. The
// remote operation shares its time budget and timeout classification with a
// fetch: a clone that outlives it is removed and reported as such.
func (w *Worker) ensureClone(ctx context.Context, repo contract.JobReposElem, remote string) error {
	clone := string(repo.ClonePath)
	unlock, err := w.fetchTurn(repo.ClonePath).lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	switch _, err := os.Stat(filepath.Join(clone, ".git")); {
	case err == nil:
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	parent := filepath.Dir(clone)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	staging := clone + "-staging-" + hex.EncodeToString(suffix)
	limited := ctx
	if w.deps.GitFetchTimeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, w.deps.GitFetchTimeout)
		defer cancel()
	}
	if _, err := runGitWithHelper(limited, 0, parent, w.deps.GitCredentialHelper,
		"clone", "--quiet", "--origin", "origin", "--branch", string(repo.MainBranch), "--", remote, staging); err != nil {
		_ = os.RemoveAll(staging)
		if ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: repo %s: %w", errFetchTimeout, repo.RepoID, err)
		}
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	if err := os.Rename(staging, clone); err != nil {
		_ = os.RemoveAll(staging)
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	return nil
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
	return runGitWithHelper(ctx, timeout, dir, "", args...)
}

// runGitWithHelper is runGit with one addition: a non-empty helper becomes
// git's only configured credential helper for this call alone (ADR 0031),
// explicit and never combined with any other. Every other call keeps none,
// so a local operation that carries no credential helper of its own never
// gains one by inheriting a prior call's configuration.
func runGitWithHelper(ctx context.Context, timeout time.Duration, dir, helper string, args ...string) ([]byte, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	// Replacement refs would substitute other bytes under a commit. The upkeep a
	// fetch starts would prune registrations of worktrees that are not the run's.
	// A new worktree's link is moved after git writes it, so it must be absolute.
	full := []string{
		"--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "worktree.useRelativePaths=false",
	}
	if helper != "" {
		// Cleared first: the explicit helper is the only one git consults.
		full = append(full, "-c", "credential.helper=", "-c", "credential.helper="+helper)
	}
	full = append(full, args...)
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
