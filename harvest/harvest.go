// Package harvest turns a writable checkout's tree into one commit on its run's own out ref
// (run-isolation: "The harvest of a writable tree"). What git itself would record when the tree is
// staged is what is checked: no ancestor, link or mode classification of its own. It depends on
// nothing but gitx, contract and the standard library.
package harvest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
)

// OwnerFile is Prepare's own marker, naming the run a workspace belongs to (worker/prepare's
// ClaimWorkspace): never the agent's work, so the harvest leaves it out of enumeration and staging
// (run-isolation: "Prepare's .faro-owner is never the agent's work"). Exported so worker/prepare
// names the same file.
const OwnerFile = ".faro-owner"

// ownerPathspec names the root OwnerFile alone, never a same-named path elsewhere in the tree.
const ownerPathspec = ":(top,literal)" + OwnerFile

// StepError is a harvest failure that is no refusal of the tree: Step names what failed ("scanner", "scratch" or
// the git subcommand), so a run's end records why (run-isolation: "The harvest of a writable tree").
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string { return "harvest: " + e.Step + ": " + e.Err.Error() }

func (e *StepError) Unwrap() error { return e.Err }

// Limits bounds what a harvest may record.
type Limits struct {
	MaxChangedFiles int
	MaxChangedBytes int
	MaxFileBytes    int
}

// Request is one harvest: Clone is the repo's configured clone, holding the objects and refs a
// harvest writes (its git dir is <Clone>/.git); Workspace is the run's own independent checkout,
// read as data only, at Base. Scratch does not exist yet; Harvest creates it 0700 for the scratch
// index. Message is the commit message, used close to verbatim but for a Faro-Sensitive trailer
// per Sensitive path the commit changes. TreePolicy is what the run's outcome says to do with the tree
// (contract.TreePolicy). GitTimeout bounds each git call; zero leaves only ctx.
type Request struct {
	Clone, Workspace, Scratch string
	Base                      contract.GitSHA
	Run                       contract.UUID
	// ProtectedBase, when set, is main's commit after an integrate conflict return: a protected path main changed
	// since the task forked, which the tree keeps as main has it (a rebase carries it), is not the agent's to be
	// refused for, nor one the test author also changed that the tree holds as the rebase merges them. Every other path is checked against Base as usual.
	ProtectedBase contract.GitSHA
	Protected     []contract.RelPath
	// ProtectedExact is every protected output's diff path (run-isolation: "Protected outputs
	// match exactly"), refused on a whole-path match alone, never Protected's component rule, so a
	// same-named path elsewhere stays ordinary work.
	ProtectedExact []contract.RelPath
	Sensitive      []contract.RelPath
	Limits         Limits
	Author         contract.GitIdentity
	When           time.Time
	Message        string
	TreePolicy     contract.TreePolicy
	// DropProtected leaves each ProtectedExact path the tree changes that TestPaths names (every one when TestPaths is
	// empty) out of the recorded tree and reports it as Output.Dropped instead of refusing it (run-isolation: "A
	// protected test edit returns by declared rule"). It is ignored with a ProtectedBase, whose tree carries main's
	// own changes.
	DropProtected bool
	// TestPaths is the repo contract's test_paths, matched as Protected is.
	TestPaths  []contract.RelPath
	Scanner    SecretScanner
	GitTimeout time.Duration
}

// Output is what a harvest recorded: nil with a nil error means an unchanged tree that
// Request.TreePolicy let stand.
type Output struct {
	Commit, Tree contract.GitSHA
	Ref          string
	// Base is the commit the output is recorded on: req.Base, or req.ProtectedBase when the tree carries main's changes.
	Base contract.GitSHA
	// Dropped is what Request.DropProtected left out of the tree, else nil. An output with Dropped set is
	// recorded even when nothing else changed: its commit is then empty.
	Dropped *Dropped
	// Changed is the paths the recorded commit changes against Base, in git's order: the code a return that dropped
	// protected edits keeps.
	Changed []string
}

// Dropped is the protected edits a harvest left out of its tree: their paths in git's order and the diff of them
// against Request.Base, as git prints it.
type Dropped struct {
	Paths []string
	Diff  string
}

// SecretScanner scans a harvest's commit, written but not yet referenced, and its message, before
// anything points at it. A non-empty list is a leak: where each secret is and by which rule, never the
// secret or its match (run-isolation: "The harvest of a writable tree").
type SecretScanner interface {
	Scan(ctx context.Context, repo string, base, commit contract.GitSHA, message string) ([]contract.SecretFinding, error)
}

// Refusal is the error of every harvest a check stopped. Reason is "no_change", "limit" or
// "gitlink" (class harvest_refused), "protected" (permission_violation) or "secret"
// (secret_in_output). Path, empty for "no_change" and a tree-wide "limit", names the offending
// path; a secret refusal leaves it empty and carries Findings instead, which name a file and line
// but never the match, so the owner can tell a false positive from a leak.
type Refusal struct {
	Class    contract.FailureClass
	Reason   string
	Path     string
	Findings []contract.SecretFinding
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("harvest: %s(%s) %s", r.Class, r.Reason, r.Path)
}

// refuse builds a Refusal of class and reason naming path.
func refuse(class contract.FailureClass, reason, path string) error {
	return &Refusal{Class: class, Reason: reason, Path: path}
}

func refuseHarvest(reason, path string) error {
	return refuse(contract.FailureClassHarvestRefused, reason, path)
}

// Harvest turns req's workspace tree into one commit on refs/faro/out/<req.Run, 32 hex> of
// req.Clone, created only: an existing out ref is never moved. It returns a nil Output with a nil
// error for an unchanged tree its policy lets stand; every other refusal is a *Refusal. Before
// writing any object it refuses a tree changing more paths or bytes than req.Limits allow; once
// staged, it refuses a gitlink or a protected path the staged tree records, over the diff against
// req.Base; its scanner then reads the written commit, not yet referenced, and its message.
func Harvest(ctx context.Context, req Request) (*Output, error) {
	if req.Scanner == nil {
		return nil, &StepError{Step: "scanner", Err: errors.New("no secret scanner configured")}
	}
	if err := os.Mkdir(req.Scratch, 0o700); err != nil {
		return nil, &StepError{Step: "scratch", Err: err}
	}
	g := gitRunner{req: req, env: []string{"GIT_INDEX_FILE=" + filepath.Join(req.Scratch, "index")}}
	if _, err := g.run(ctx, "read-tree", string(req.Base)); err != nil {
		return nil, &StepError{Step: "read-tree", Err: err}
	}
	changes, err := changedPaths(ctx, g)
	if err != nil {
		return nil, err
	}
	if err := checkLimits(changes, req.Limits); err != nil {
		return nil, err
	}
	tree, err := stage(ctx, g)
	if err != nil {
		return nil, err
	}
	var dropped *Dropped
	if req.DropProtected && (req.ProtectedBase == "" || req.ProtectedBase == req.Base) {
		if tree, dropped, err = withoutProtectedExact(ctx, g, req, tree); err != nil {
			return nil, err
		}
	}
	baseTreeRaw, err := g.run(ctx, "rev-parse", string(req.Base)+"^{tree}")
	if err != nil {
		return nil, &StepError{Step: "rev-parse", Err: err}
	}
	unchanged := tree == contract.GitSHA(strings.TrimSpace(string(baseTreeRaw)))
	switch {
	case !unchanged && req.TreePolicy == contract.TreePolicyUnchanged:
		return nil, refuse(contract.FailureClassInvalidOutput, "changed", "")
	case unchanged && (req.TreePolicy == contract.TreePolicyEmptyCommit || dropped != nil):
		// The empty commit falls through to the ordinary write: its diff is empty, its message is scanned.
	case unchanged && req.TreePolicy == contract.TreePolicyChanged:
		return nil, refuseHarvest("no_change", "")
	case unchanged:
		return nil, nil
	}
	diff, err := diffTree(ctx, g, req.Base, tree)
	if err != nil {
		return nil, err
	}
	if path, ok := firstGitlink(diff); ok {
		return nil, refuseHarvest("gitlink", path)
	}
	protectedDiff, recorded, parent := diff, diff, req.Base
	if req.ProtectedBase != "" && req.ProtectedBase != req.Base {
		var carried bool
		var vsMain []diffEntry
		protectedDiff, vsMain, carried, err = withoutMainsOwnChanges(ctx, g, req, tree, diff)
		if err != nil {
			return nil, err
		}
		if carried {
			// The commit's parent is main's, so what it changes, and the trailers say, is the tree against main.
			parent, recorded = req.ProtectedBase, vsMain
		}
	}
	if path, ok := firstMatch(protectedDiff, req.Protected); ok {
		return nil, refuse(contract.FailureClassPermissionViolation, "protected", path)
	}
	if path, ok := firstExactMatch(protectedDiff, req.ProtectedExact); ok {
		return nil, refuse(contract.FailureClassPermissionViolation, "protected", path)
	}
	message := req.Message + sensitiveTrailers(recorded, req.Sensitive)
	commit, err := commitTree(ctx, g, req, parent, tree, message)
	if err != nil {
		return nil, err
	}
	findings, err := req.Scanner.Scan(ctx, req.Clone, parent, commit, message)
	if err != nil {
		return nil, &StepError{Step: "scanner", Err: err}
	}
	if len(findings) > 0 {
		return nil, &Refusal{Class: contract.FailureClassSecretInOutput, Reason: "secret", Findings: findings}
	}
	ref, err := createRef(ctx, g, req.Run, commit)
	if err != nil {
		return nil, err
	}
	return &Output{Commit: commit, Tree: tree, Ref: ref, Base: parent, Dropped: dropped, Changed: changedOf(recorded)}, nil
}

// withoutProtectedExact resets in the scratch index every path tree changes against req.Base that req.ProtectedExact
// names and req.TestPaths calls a test (a contract or gate script is none and stays the refusal's), and returns the
// tree that results with the diff it left out; tree itself when there is none.
func withoutProtectedExact(ctx context.Context, g gitRunner, req Request, tree contract.GitSHA) (contract.GitSHA, *Dropped, error) {
	diff, err := diffTree(ctx, g, req.Base, tree)
	if err != nil {
		return "", nil, err
	}
	var paths, specs []string
	for _, e := range diff {
		if slices.Contains(req.ProtectedExact, contract.RelPath(e.path)) &&
			(len(req.TestPaths) == 0 || matchesAny(req.TestPaths, e.components)) {
			paths = append(paths, e.path)
			specs = append(specs, ":(top,literal)"+e.path)
		}
	}
	if len(paths) == 0 {
		return tree, nil, nil
	}
	patch, err := g.run(ctx, append([]string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color",
		string(req.Base), string(tree), "--"}, specs...)...)
	if err != nil {
		return "", nil, &StepError{Step: "diff", Err: err}
	}
	if _, err := g.run(ctx, append([]string{"reset", "-q", string(req.Base), "--"}, specs...)...); err != nil {
		return "", nil, &StepError{Step: "reset", Err: err}
	}
	raw, err := g.run(ctx, "write-tree")
	if err != nil {
		return "", nil, &StepError{Step: "write-tree", Err: err}
	}
	return contract.GitSHA(strings.TrimSpace(string(raw))), &Dropped{Paths: paths, Diff: string(patch)}, nil
}

// Snapshot is the tree req.Workspace holds over req.Base, as Harvest would stage it, with every path under an
// exclude (a path from the work tree root) and the owner marker left out; it writes that tree's objects into
// req.Clone and nothing else, no commit and no ref. req.Scratch must not exist yet, as for Harvest. An integrate run
// uses it to record what an archiving command changed in its checkout before the check runs.
func Snapshot(ctx context.Context, req Request, exclude ...string) (contract.GitSHA, error) {
	if err := os.Mkdir(req.Scratch, 0o700); err != nil {
		return "", &StepError{Step: "scratch", Err: err}
	}
	g := gitRunner{req: req, env: []string{"GIT_INDEX_FILE=" + filepath.Join(req.Scratch, "index")}}
	if _, err := g.run(ctx, "read-tree", string(req.Base)); err != nil {
		return "", &StepError{Step: "read-tree", Err: err}
	}
	pathspecs := make([]string, 0, len(exclude))
	for _, p := range exclude {
		pathspecs = append(pathspecs, ":(top,literal)"+p)
	}
	return stage(ctx, g, pathspecs...)
}

// gitRunner runs git of req over its scratch index, with none of the workspace's own
// configuration (ADR 0031, run-isolation: "Faro's clone is the git dir").
type gitRunner struct {
	req Request
	env []string
}

func (g gitRunner) run(ctx context.Context, args ...string) ([]byte, error) {
	full := append([]string{
		"--git-dir=" + filepath.Join(g.req.Clone, ".git"), "--work-tree=" + g.req.Workspace,
		"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false",
	}, args...)
	return gitx.Run(ctx, gitx.Options{Timeout: g.req.GitTimeout, Env: g.env}, g.req.Workspace, full...)
}

// change is one path ls-files reported before any write, with its current size for the limits.
type change struct {
	path string
	size int64
}

// changedPaths reads the scratch index's own view of the workspace: every path added, modified or
// deleted since req.Base, deduplicated, with its current on-disk size (zero for a deletion).
func changedPaths(ctx context.Context, g gitRunner) ([]change, error) {
	raw, err := g.run(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--modified", "--deleted", "--", ".")
	if err != nil {
		return nil, &StepError{Step: "ls-files", Err: err}
	}
	seen := map[string]bool{}
	var out []change
	for _, p := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		if p == "" || p == OwnerFile || seen[p] {
			continue
		}
		seen[p] = true
		size, err := sizeOf(filepath.Join(g.req.Workspace, filepath.FromSlash(p)))
		if err != nil {
			return nil, err
		}
		out = append(out, change{path: p, size: size})
	}
	return out, nil
}

// sizeOf is full's own size on disk, without following a final symlink, zero for a path no longer
// there (deleted, or hidden behind an ancestor a later change replaced).
func sizeOf(full string) (int64, error) {
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("harvest: %s: %w", full, err)
	default:
		return info.Size(), nil
	}
}

func checkLimits(changes []change, limits Limits) error {
	if len(changes) > limits.MaxChangedFiles {
		return refuseHarvest("limit", "")
	}
	var total int64
	for _, c := range changes {
		if c.size > int64(limits.MaxFileBytes) {
			return refuseHarvest("limit", c.path)
		}
		total += c.size
	}
	if total > int64(limits.MaxChangedBytes) {
		return refuseHarvest("limit", "")
	}
	return nil
}

// stage records every change the workspace holds against req.Base's tree, the owner marker and each
// leave path (a literal pathspec) aside, and returns the resulting tree. A leave path is excluded from the
// add so no object is written for it, unless the repo ignores something there: git refuses an exclude
// pathspec naming an ignored path, and add never records ignored files anyway. Every leave path is then
// reset to the base, which covers whatever the add did record.
func stage(ctx context.Context, g gitRunner, leave ...string) (contract.GitSHA, error) {
	leave = append([]string{ownerPathspec}, leave...)
	add := []string{"add", "--all", "--", "."}
	for _, spec := range leave {
		ignored, err := g.run(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", spec)
		if err != nil {
			return "", &StepError{Step: "ls-files", Err: err}
		}
		if len(ignored) == 0 {
			add = append(add, ":(exclude,top,literal)"+strings.TrimPrefix(spec, ":(top,literal)"))
		}
	}
	if _, err := g.run(ctx, add...); err != nil {
		return "", &StepError{Step: "add", Err: err}
	}
	if _, err := g.run(ctx, append([]string{"reset", "-q", string(g.req.Base), "--"}, leave...)...); err != nil {
		return "", &StepError{Step: "reset", Err: err}
	}
	raw, err := g.run(ctx, "write-tree")
	if err != nil {
		return "", &StepError{Step: "write-tree", Err: err}
	}
	return contract.GitSHA(strings.TrimSpace(string(raw))), nil
}

// diffEntry is one line of `diff-tree --raw` between req.Base and the staged tree.
type diffEntry struct {
	path       string
	newMode    string
	components []string
}

// diffTree is what the staged tree changes against base, in git's own path order: what staging
// would actually record, hidden deletions behind a replaced ancestor included, with no classifying
// pass of its own (run-isolation: "What git would record is what is checked").
func diffTree(ctx context.Context, g gitRunner, base, tree contract.GitSHA) ([]diffEntry, error) {
	raw, err := g.run(ctx, "diff-tree", "-r", "-z", "--raw", string(base), string(tree))
	if err != nil {
		return nil, &StepError{Step: "diff-tree", Err: err}
	}
	parts := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	var out []diffEntry
	for i := 0; i+1 < len(parts); i += 2 {
		fields := strings.Fields(parts[i])
		if len(fields) < 5 {
			continue
		}
		path := parts[i+1]
		out = append(out, diffEntry{path: path, newMode: fields[1], components: strings.Split(path, "/")})
	}
	return out, nil
}

// withoutMainsOwnChanges drops from diff (the tree against req.Base) the paths main changed since the task forked
// and the tree still holds as the 3-way merge of the task's base and main has them (what a rebase yields). A path the
// tree differs from that merge at, one the merge conflicts at, or one main never touched (write_tests' tests the agent
// deletes, a file it adds or edits), stays refusable. carried reports that the run
// changed every path main changed, so its tree took main in (a rebase or a merge, its conflicts resolved): the output
// is then recorded on main's commit, which the next integrate merges from; treeVsMain is what that commit changes. A
// tree that left a path main changed as the task had it did not take main in, and stays recorded on Base so that
// landing conflicts instead of undoing main. A path both sides changed identically needs no touch by the run.
func withoutMainsOwnChanges(
	ctx context.Context, g gitRunner, req Request, tree contract.GitSHA, diff []diffEntry,
) (out, treeVsMain []diffEntry, carried bool, err error) {
	raw, err := g.run(ctx, "merge-base", string(req.Base), string(req.ProtectedBase))
	if err != nil {
		return nil, nil, false, &StepError{Step: "merge-base", Err: err}
	}
	forkPoint := contract.GitSHA(strings.TrimSpace(string(raw)))
	mainChanged, err := diffTree(ctx, g, forkPoint, req.ProtectedBase)
	if err != nil {
		return nil, nil, false, err
	}
	treeVsMain, err = diffTree(ctx, g, req.ProtectedBase, tree)
	if err != nil {
		return nil, nil, false, err
	}
	// What rebasing the task's own earlier commits (the test author's among them) onto main yields is what the run may
	// hold without having edited a path. A path that rebase conflicts at has no such content, so any resolution of it
	// is the run's own edit: taking main's side would silently drop the test author's work.
	merged, conflicted, err := mergedWithMain(ctx, g, req, forkPoint)
	if err != nil {
		return nil, nil, false, err
	}
	vsMerged, err := diffTree(ctx, g, merged, tree)
	if err != nil {
		return nil, nil, false, err
	}
	exempt := make(map[string]bool, len(mainChanged))
	for _, e := range mainChanged {
		exempt[e.path] = true
	}
	for _, e := range vsMerged {
		delete(exempt, e.path)
	}
	for path := range conflicted {
		delete(exempt, path)
	}
	touched := make(map[string]bool, len(diff))
	for _, e := range diff {
		touched[e.path] = true
		if !exempt[e.path] {
			out = append(out, e)
		}
	}
	carried = len(mainChanged) > 0
	for _, e := range mainChanged {
		carried = carried && (exempt[e.path] || touched[e.path])
	}
	return out, treeVsMain, carried, nil
}

// mergedWithMain is the tree of the 3-way merge of req.Base and req.ProtectedBase over forkPoint, which a rebase of the
// task's earlier commits onto main would produce, and the paths it conflicts at (git exit 1; those hold markers in it).
func mergedWithMain(
	ctx context.Context, g gitRunner, req Request, forkPoint contract.GitSHA,
) (contract.GitSHA, map[string]bool, error) {
	raw, err := g.run(ctx, "merge-tree", "--write-tree", "--name-only", "-z", "--no-messages",
		"--merge-base="+string(forkPoint), string(req.ProtectedBase), string(req.Base))
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", nil, &StepError{Step: "merge-tree", Err: err}
		}
	}
	fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	conflicted := map[string]bool{}
	for _, p := range fields[1:] {
		if p != "" {
			conflicted[p] = true
		}
	}
	return contract.GitSHA(fields[0]), conflicted, nil
}

// changedOf is the paths of diff.
func changedOf(diff []diffEntry) []string {
	out := make([]string, len(diff))
	for i, e := range diff {
		out[i] = e.path
	}
	return out
}

// firstGitlink is the first entry diff recorded at mode 160000 (a nested repository, a filled
// gitlink or a tracked path a nested repository now replaces), in git's own order.
func firstGitlink(diff []diffEntry) (string, bool) {
	for _, e := range diff {
		if e.newMode == "160000" {
			return e.path, true
		}
	}
	return "", false
}

// firstMatch is the first entry diff changes that matches one of entries, in git's own order.
func firstMatch(diff []diffEntry, entries []contract.RelPath) (string, bool) {
	for _, e := range diff {
		if matchesAny(entries, e.components) {
			return e.path, true
		}
	}
	return "", false
}

// firstExactMatch is the first entry diff changes whose whole path, never a component, matches one
// of exact (run-isolation: "Protected outputs match exactly").
func firstExactMatch(diff []diffEntry, exact []contract.RelPath) (string, bool) {
	for _, e := range diff {
		if slices.Contains(exact, contract.RelPath(e.path)) {
			return e.path, true
		}
	}
	return "", false
}

// matchesAny reports whether components matches any of entries, the any-prefix rule
// MatchesAnyProtected names, at any depth: a nested match (an entry holding the changed path, or
// the changed path itself) counts the same as a direct one.
func matchesAny(entries []contract.RelPath, components []string) bool {
	for k := 1; k <= len(components); k++ {
		if MatchesAnyProtected(entries, components[:k]) {
			return true
		}
	}
	return false
}

// sensitiveTrailers is one "Faro-Sensitive: <path>" line per entry diff changes that matches
// sensitive, in git's own path order.
func sensitiveTrailers(diff []diffEntry, sensitive []contract.RelPath) string {
	var b strings.Builder
	for _, e := range diff {
		if matchesAny(sensitive, e.components) {
			b.WriteString("Faro-Sensitive: " + e.path + "\n")
		}
	}
	return b.String()
}

// commitTree writes tree as a commit of parent, with req.Author and req.When as both author and
// committer and message verbatim.
func commitTree(ctx context.Context, g gitRunner, req Request, parent, tree contract.GitSHA, message string) (contract.GitSHA, error) {
	env := append([]string{}, g.env...)
	stamp := fmt.Sprintf("@%d +0000", req.When.Unix())
	env = append(env,
		"GIT_AUTHOR_NAME="+req.Author.Name, "GIT_AUTHOR_EMAIL="+req.Author.Email, "GIT_AUTHOR_DATE="+stamp,
		"GIT_COMMITTER_NAME="+req.Author.Name, "GIT_COMMITTER_EMAIL="+req.Author.Email, "GIT_COMMITTER_DATE="+stamp,
	)
	raw, err := gitx.Run(ctx, gitx.Options{Timeout: req.GitTimeout, Env: env}, req.Workspace,
		"--git-dir="+filepath.Join(req.Clone, ".git"), "commit-tree", string(tree), "-p", string(parent), "-m", message)
	if err != nil {
		return "", &StepError{Step: "commit-tree", Err: err}
	}
	return contract.GitSHA(strings.TrimSpace(string(raw))), nil
}

// createRef creates refs/faro/out/<run, 32 hex> at commit, failing if it already exists.
func createRef(ctx context.Context, g gitRunner, run contract.UUID, commit contract.GitSHA) (string, error) {
	ref := "refs/faro/out/" + strings.ReplaceAll(string(run), "-", "")
	zero := strings.Repeat("0", 40)
	if _, err := g.run(ctx, "update-ref", ref, string(commit), zero); err != nil {
		return "", &StepError{Step: "update-ref", Err: err}
	}
	return ref, nil
}
