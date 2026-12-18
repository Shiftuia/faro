// Package prepare builds a job's workspace: repo checkout, pins, the repo contract, workspace and
// temp directories, and the read-only integrity snapshot. It is worker's own Prepare half; worker
// keeps the exec half.
package prepare

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/gitx"
)

// The files of a run directory this package reads or writes.
const (
	tempFile     = "temp.json"
	checkoutFile = "checkout.json"
)

// repoContractFile is a repo's own declaration, at its root.
const repoContractFile = "faro-contract.toml"

// registrationOwnerFile is what Faro puts in a registration it made, naming the
// run.
const registrationOwnerFile = "faro-owner"

// ErrRepoContract marks a declaration that cannot be applied: the run it
// belongs to ends as a protocol error.
var ErrRepoContract = errors.New("worker/prepare: invalid repo contract")

// tempRecord keeps, for every later reader of the run directory, where under the
// job's temp root Prepare put the run's temp directory (origin main may move),
// and, once TempDir has made it, its own path: a fresh MkdirTemp name cannot be
// derived again.
type tempRecord struct {
	Root contract.RelPath `json:"root"`
	Dir  string           `json:"dir,omitempty"`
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
	if err := OwnsWorkspace(job); err != nil {
		return err
	}
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain:
		if len(job.Repos) != 1 {
			return errors.New("worker/prepare: a ro-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], pins, workspace, run, string(job.Paths.RunDir))
	case contract.WorkspaceKindRoMainSet:
		for _, repo := range job.Repos {
			name := string(repo.RepoID)
			if name != filepath.Base(name) || !filepath.IsLocal(name) || name == "." || name == ownerFile {
				return errors.New("worker/prepare: repo id " + name + " cannot name a directory")
			}
			target := filepath.Join(workspace, name)
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("worker/prepare: directory: %w", err)
			}
			if err := c.attach(ctx, repo, pins, target, run, string(job.Paths.RunDir)); err != nil {
				return err
			}
		}
		return nil
	case contract.WorkspaceKindDir, contract.WorkspaceKindRwMain, contract.WorkspaceKindWorkdir:
		return errors.New("worker/prepare: no repo checkout is built for a " + string(job.WorkspaceKind) + " workspace")
	default:
		return errors.New("worker/prepare: unknown workspace kind " + string(job.WorkspaceKind))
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
		return errors.New("worker/prepare: repo " + string(repo.RepoID) + " tracks " + ownerFile)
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
		return fmt.Errorf("worker/prepare: worktree: %w", err)
	}
	// git adds a worktree only to an empty directory, and a workspace already
	// holds its owner: the worktree is made in a directory inside target and its
	// link moved up.
	// A name no earlier add used: a registration left by an interrupted add, or a
	// foreign one, may still name any older staging path.
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("worker/prepare: worktree: %w", err)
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
			return errors.New("worker/prepare: checkout record names " + name)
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
				return fmt.Errorf("worker/prepare: earlier checkout: %w", err)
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
		return fmt.Errorf("worker/prepare: worktree: %w", err)
	}
	// The registration still names the link's old place. Only it is rewritten.
	if err := writeFile(filepath.Join(registration, "gitdir"), []byte(link+"\n")); err != nil {
		return err
	}
	if err := os.Remove(staging); err != nil {
		return fmt.Errorf("worker/prepare: worktree: %w", err)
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
		return false, fmt.Errorf("worker/prepare: earlier checkout: %w", err)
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
		return false, fmt.Errorf("worker/prepare: earlier checkout: %w", err)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return false, fmt.Errorf("worker/prepare: earlier checkout: %w", err)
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
		return fmt.Errorf("worker/prepare: earlier checkout: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() == ownerFile {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("worker/prepare: earlier checkout: %w", err)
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

// ChooseTempRoot reads the declarations of an execute job's repos and records
// where the primary repo wants the run's temp directory, read at gitTimeout. A
// deliver job's target declaration belongs to its own delivery, never to this.
func ChooseTempRoot(ctx context.Context, job contract.Job, pins Pins, gitTimeout time.Duration) error {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
	case contract.WorkspaceKindDir, contract.WorkspaceKindRwMain, contract.WorkspaceKindWorkdir:
		return nil
	default:
		return errors.New("worker/prepare: unknown workspace kind " + string(job.WorkspaceKind))
	}
	record := tempRecord{Root: "."}
	chosen := false
	// Every declaration is checked, whichever of them is applied.
	for _, repo := range job.Repos {
		pin, err := pinOf(pins, repo)
		if err != nil {
			return err
		}
		declared, err := ReadRepoContract(ctx, gitTimeout, repo, pin)
		if err != nil {
			return err
		}
		if !chosen && repo.Kind == contract.RepoKindPrimary && declared != nil && declared.TempRoot != nil {
			record.Root, chosen = *declared.TempRoot, true
		}
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), tempFile), record)
}

// TempRoot is the directory the run's temp directory is made in: the job's temp
// root, or what Prepare recorded under it.
func TempRoot(job contract.Job) (string, error) {
	base := string(job.Paths.TempRoot)
	if own, err := HasRunDir(job); err != nil || !own {
		return base, err
	}
	var record tempRecord
	found, err := readJSON(filepath.Join(string(job.Paths.RunDir), tempFile), &record)
	if err != nil || !found {
		return base, err
	}
	// The payload can write its run directory, so the record is checked again.
	if !filepath.IsLocal(string(record.Root)) {
		return "", errors.New("worker/prepare: the temp root of run " + string(job.StageRunID) + " leaves " + base)
	}
	return filepath.Join(base, string(record.Root)), nil
}

// backfillNullableMembers sets an explicit null in table for every pointer-typed, non-test field of
// contract.RepoContract absent from it, so a kept-generic caller never hardcodes which members a
// future contract version makes nullable.
func backfillNullableMembers(table map[string]any) {
	t := reflect.TypeFor[contract.RepoContract]()
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Type.Kind() != reflect.Pointer {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" {
			continue
		}
		if _, ok := table[name]; !ok {
			table[name] = nil
		}
	}
}

// checkTimeoutFault names a [dev.check] timeout_s outside 1..contract.MaxCheckTimeoutS. The schema refuses it too,
// but behind [dev]'s anyOf its error names no member, so the owner could not tell which number to fix.
func checkTimeoutFault(table map[string]any) string {
	dev, _ := table["dev"].(map[string]any)
	check, _ := dev["check"].(map[string]any)
	n, ok := check["timeout_s"].(int64)
	if !ok || (n >= 1 && n <= contract.MaxCheckTimeoutS) {
		return ""
	}
	return fmt.Sprintf("[dev.check] timeout_s %d is outside 1..%d", n, contract.MaxCheckTimeoutS)
}

// ReadRepoContract reads a repo's declaration at commit, never from a working
// tree, so that a task cannot loosen its own rules. A repo without one
// declares nothing and returns nil. A Deliverer adapter reads its own
// target's repo contract through this the same way Prepare does.
func ReadRepoContract(
	ctx context.Context,
	timeout time.Duration,
	repo contract.JobReposElem,
	commit contract.GitSHA,
) (*contract.RepoContract, error) {
	entry, err := treeEntry(ctx, timeout, repo, string(commit), repoContractFile)
	if err != nil || entry == "" {
		return nil, err
	}
	invalid := func(why string) error {
		return fmt.Errorf("%w: repo %s: %s", ErrRepoContract, repo.RepoID, why)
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
		return nil, fmt.Errorf("worker/prepare: git ls-tree: size of %s: %w", repoContractFile, err)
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
	if why := checkTimeoutFault(table); why != "" {
		return nil, invalid(why)
	}
	// TOML has no null: an omitted nullable member of the contract is one.
	backfillNullableMembers(table)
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
	case string, int64:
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

// pinOf is the repo's pin. A repo without one is refused: nothing else may choose
// its commit.
func pinOf(pins Pins, repo contract.JobReposElem) (contract.GitSHA, error) {
	pin, ok := pins[repo.RepoID]
	if !ok || pin == "" {
		return "", errors.New("worker/prepare: no pin for repo " + string(repo.RepoID))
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

// runGit runs git in dir with the hardened settings of gitx (ADR 0031). A zero
// timeout leaves only ctx.
func runGit(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	out, err := gitx.Run(ctx, gitx.Options{Timeout: timeout}, dir, args...)
	if err != nil {
		return nil, err
	}
	return out, nil
}
