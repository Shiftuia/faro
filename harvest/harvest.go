// Package harvest turns a writable checkout's tree into one commit on its run's own out ref
// (run-isolation: "The harvest of a writable tree"). Its checks run first, over a copy and the
// checkout's own metadata alone: nothing is written to the clone until they pass. It depends on
// nothing but gitx, contract and the standard library.
package harvest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
)

// OwnerFile is Prepare's own marker, naming the run a workspace belongs to (worker/prepare's
// ClaimWorkspace): never the agent's work, so the harvest leaves it out of enumeration, items and
// staging (run-isolation: "Prepare's .faro-owner is never the agent's work"). Exported so
// worker/prepare names the same file.
const OwnerFile = ".faro-owner"

// ownerPathspec excludes the root OwnerFile alone, never a same-named path elsewhere in the tree.
var ownerPathspec = ":(top,literal,exclude)" + OwnerFile

// Limits bounds what a harvest may record.
type Limits struct {
	MaxChangedFiles int
	MaxChangedBytes int
	MaxFileBytes    int
}

// Request is one harvest: Clone is the repo's configured clone, holding the objects and refs a
// harvest writes (its git dir is <Clone>/.git); Workspace is the run's own independent checkout,
// read as data only, at Base. Scratch does not exist yet; Harvest creates it 0700 for the scratch
// index and the scanner's own copies. Message is the commit message, used close to verbatim.
// RequireChange refuses an unchanged tree instead of returning a nil Output. GitTimeout bounds
// each git call; zero leaves only ctx.
type Request struct {
	Clone, Workspace, Scratch string
	Base                      contract.GitSHA
	Run                       contract.UUID
	Protected                 []contract.RelPath
	Limits                    Limits
	Author                    contract.GitIdentity
	When                      time.Time
	Message                   string
	RequireChange             bool
	Scanner                   SecretScanner
	GitTimeout                time.Duration
}

// Output is what a harvest recorded: nil with a nil error means an unchanged tree that
// Request.RequireChange let stand (a blocked result).
type Output struct {
	Commit, Tree contract.GitSHA
	Ref          string
}

// ItemKind names what a scanned Item holds.
type ItemKind string

const (
	ItemContent    ItemKind = "content"
	ItemLinkTarget ItemKind = "link_target"
	ItemPath       ItemKind = "path"
	ItemMessage    ItemKind = "message"
)

// Item is one thing a SecretScanner reads: a changed file's bytes, a changed link's target, the
// one ItemPath item (every changed path, one per line, Path empty) or the one ItemMessage item
// (Path empty).
type Item struct {
	Kind ItemKind
	Path string
	Data []byte
}

// Finding names a rule a SecretScanner's report matched, by the index of items it was given.
type Finding struct {
	Rule string
	Item int
}

// SecretScanner scans every item of a harvest once, before anything is written to the clone.
type SecretScanner interface {
	Scan(ctx context.Context, scratch string, items []Item) ([]Finding, error)
}

// Refusal is the error of every harvest a check stopped before anything was written. Reason is
// "no_change", "limit", "gitlink", "git_dir", "link", "mode" (class harvest_refused), "protected"
// (permission_violation) or a gitleaks rule id (secret_in_output). Item and Path, set only for a
// secret_in_output refusal, name the finding's item; Path is empty for an ItemPath or ItemMessage
// finding, and this type's Error never repeats a scanned secret.
type Refusal struct {
	Class  contract.FailureClass
	Reason string
	Path   string
	Item   ItemKind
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
// error for an unchanged tree when !req.RequireChange; every other refusal is a *Refusal.
func Harvest(ctx context.Context, req Request) (*Output, error) {
	if req.Scanner == nil {
		return nil, errors.New("harvest: no secret scanner configured")
	}
	if err := os.Mkdir(req.Scratch, 0o700); err != nil {
		return nil, fmt.Errorf("harvest: scratch: %w", err)
	}
	g := gitRunner{req: req, env: []string{"GIT_INDEX_FILE=" + filepath.Join(req.Scratch, "index")}}
	if _, err := g.run(ctx, "read-tree", string(req.Base)); err != nil {
		return nil, fmt.Errorf("harvest: read-tree: %w", err)
	}
	changes, err := changedPaths(ctx, g, req.Workspace)
	if err != nil {
		return nil, err
	}
	modes, err := indexModes(ctx, g)
	if err != nil {
		return nil, err
	}
	changes, err = classify(ctx, g, changes, req.Workspace, modes)
	if err != nil {
		return nil, wrapPathRefusal(ctx, req, err)
	}
	if err := checkLimits(changes, req.Limits); err != nil {
		return nil, wrapPathRefusal(ctx, req, err)
	}
	if err := checkProtected(changes, req.Protected); err != nil {
		return nil, wrapPathRefusal(ctx, req, err)
	}
	items, err := readItems(changes, req)
	if err != nil {
		return nil, err
	}
	findings, err := req.Scanner.Scan(ctx, req.Scratch, items)
	if err != nil {
		return nil, fmt.Errorf("harvest: scan: %w", err)
	}
	if err := validateFindings(findings, len(items)); err != nil {
		return nil, err
	}
	if len(findings) > 0 {
		primary := items[findings[0].Item]
		path := primary.Path
		// A secret in the path listing itself means some changed path's own spelling is the
		// secret: no finding may then name a path, since the one holding it is unknown and any
		// other would still repeat it verbatim.
		for _, f := range findings {
			if items[f.Item].Kind == ItemPath {
				path = ""
				break
			}
		}
		return nil, &Refusal{Class: contract.FailureClassSecretInOutput, Reason: findings[0].Rule, Path: path, Item: primary.Kind}
	}
	return commit(ctx, g, req, changes)
}

// validateFindings rejects a Finding with an empty rule or an item index out of range as an
// error, never a refusal: the port's own answer is checked the same way Harvest checks the
// gitleaks adapter's (run-isolation: "The harvest checks the port's answer the same way").
func validateFindings(findings []Finding, itemCount int) error {
	for _, f := range findings {
		if f.Rule == "" || f.Item < 0 || f.Item >= itemCount {
			return fmt.Errorf("harvest: scan: invalid finding %+v", f)
		}
	}
	return nil
}

// wrapPathRefusal confirms a refusal's own path holds no secret before it can reach the end
// report's validator_errors: a changed path is the agent's own choice, and naming it unscanned
// could publish whatever secret its own spelling held (run-isolation: "A refusal never repeats a
// secret"). A non-refusal error, or a refusal with no path to check, passes through unchanged.
func wrapPathRefusal(ctx context.Context, req Request, err error) error {
	var r *Refusal
	if !errors.As(err, &r) || r.Path == "" {
		return err
	}
	findings, scanErr := req.Scanner.Scan(ctx, req.Scratch, []Item{{Kind: ItemPath, Data: []byte(r.Path)}})
	if scanErr != nil {
		return fmt.Errorf("harvest: scan: %w", scanErr)
	}
	if verifyErr := validateFindings(findings, 1); verifyErr != nil {
		return verifyErr
	}
	if len(findings) > 0 {
		return &Refusal{Class: contract.FailureClassSecretInOutput, Reason: findings[0].Rule, Item: ItemPath}
	}
	return err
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

// change is one path ls-files reported, classified by classify.
type change struct {
	// raw is ls-files' own string, a trailing "/" marking a gitlink; path is raw without it.
	raw, path  string
	components []string
	// kind is 'd' (deletion), 'f' (regular file) or 'l' (symlink); zero until classify runs.
	kind   byte
	target string
	size   int64
}

// changedPaths reads the scratch index's own view of the workspace: every path added, modified or
// deleted since req.Base, deduplicated.
func changedPaths(ctx context.Context, g gitRunner, workspace string) ([]change, error) {
	raw, err := g.run(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--modified", "--deleted", "--", ".", ownerPathspec)
	if err != nil {
		return nil, fmt.Errorf("harvest: ls-files: %w", err)
	}
	seen := map[string]bool{}
	var out []change
	for _, p := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		path := strings.TrimSuffix(p, "/")
		out = append(out, change{raw: p, path: path, components: strings.Split(path, "/")})
	}
	return out, nil
}

// indexModes is the scratch index's own mode by path, read once: "160000" marks a path the index
// already tracks as a gitlink, whatever classify later lstats there.
func indexModes(ctx context.Context, g gitRunner) (map[string]string, error) {
	raw, err := g.run(ctx, "ls-files", "-z", "--cached", "--stage")
	if err != nil {
		return nil, fmt.Errorf("harvest: ls-files --stage: %w", err)
	}
	modes := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		meta, path, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) > 0 {
			modes[path] = fields[0]
		}
	}
	return modes, nil
}

// classify fills each listed change's kind, failing closed on the first one that is a nested
// repository, a tracked gitlink, a path under a .git component, an escaping link or a special
// file (run-isolation: "the harvest of a writable tree"), and returns changes extended with a
// deletion for every tracked path a replaced directory's link or file now hides (run-isolation:
// "What git would record is what is checked").
func classify(ctx context.Context, g gitRunner, changes []change, workspace string, modes map[string]string) ([]change, error) {
	var hidden []change
	seen := map[string]bool{}
	for i := range changes {
		c := &changes[i]
		seen[c.path] = true
		if strings.HasSuffix(c.raw, "/") || modes[c.path] == "160000" {
			return nil, refuseHarvest("gitlink", c.path)
		}
		if hasGitComponent(c.components) {
			return nil, refuseHarvest("git_dir", c.path)
		}
		if err := classifyOne(c, workspace); err != nil {
			return nil, err
		}
		if c.kind != 'l' && c.kind != 'f' {
			continue
		}
		below, err := trackedBelow(ctx, g, c.path)
		if err != nil {
			return nil, err
		}
		for _, path := range below {
			if seen[path] {
				continue
			}
			seen[path] = true
			hidden = append(hidden, change{raw: path, path: path, components: strings.Split(path, "/"), kind: 'd'})
		}
	}
	// git's own listing can omit a changed ancestor entirely once it is ignored (ls-files reads a
	// tracked path through a parent that became a link, misses one under a parent that became a
	// file, and omits an ignored path): staging drops every tracked path below such an ancestor
	// regardless, so every one of them is checked here even when nothing named the ancestor itself.
	for trackedPath := range modes {
		if seen[trackedPath] {
			continue
		}
		if ancestorHidesPath(workspace, trackedPath) {
			seen[trackedPath] = true
			hidden = append(hidden, change{raw: trackedPath, path: trackedPath, components: strings.Split(trackedPath, "/"), kind: 'd'})
		}
	}
	return append(changes, hidden...), nil
}

// ancestorHidesPath reports whether any proper ancestor directory of p, under workspace, is no
// longer a real directory on disk.
func ancestorHidesPath(workspace, p string) bool {
	for dir := path.Dir(p); dir != "." && dir != "/"; dir = path.Dir(dir) {
		info, err := os.Lstat(filepath.Join(workspace, filepath.FromSlash(dir)))
		if err != nil || !info.IsDir() {
			return true
		}
	}
	return false
}

// trackedBelow is every path the scratch index still tracks under path (a trailing "/" scopes
// ls-files to path's own subtree, never a same-named sibling), read only when classifyOne found a
// link or a regular file there: a directory keeps whatever it tracked.
func trackedBelow(ctx context.Context, g gitRunner, path string) ([]string, error) {
	raw, err := g.run(ctx, "ls-files", "-z", "--cached", "--", path+"/")
	if err != nil {
		return nil, fmt.Errorf("harvest: %s: %w", path, err)
	}
	var out []string
	for _, p := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func classifyOne(c *change, workspace string) error {
	full := filepath.Join(workspace, filepath.FromSlash(c.path))
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		c.kind = 'd'
		return nil
	case err != nil:
		return fmt.Errorf("harvest: %s: %w", c.path, err)
	case info.IsDir():
		// A tracked file now a directory of its own: if staging would record a gitlink there
		// (it has its own .git), that is the change kept, never a plain deletion.
		if _, err := os.Lstat(filepath.Join(full, ".git")); err == nil {
			return refuseHarvest("gitlink", c.path)
		}
		c.kind = 'd'
		return nil
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return fmt.Errorf("harvest: %s: %w", c.path, err)
		}
		if escapesTree(c.path, target) {
			return refuseHarvest("link", c.path)
		}
		c.kind, c.target, c.size = 'l', target, int64(len(target))
		return nil
	case info.Mode().IsRegular():
		c.kind, c.size = 'f', info.Size()
		return nil
	default:
		return refuseHarvest("mode", c.path)
	}
}

// hasGitComponent reports whether any of components case-insensitively equals ".git".
func hasGitComponent(components []string) bool {
	for _, c := range components {
		if strings.EqualFold(c, ".git") {
			return true
		}
	}
	return false
}

// escapesTree reports whether a symlink at relPath pointing at target, absolute or relative,
// resolves outside the tree after lexical cleaning from the link's own directory.
func escapesTree(relPath, target string) bool {
	if path.IsAbs(target) {
		return true
	}
	joined := path.Clean(path.Join(path.Dir(relPath), target))
	return joined == ".." || strings.HasPrefix(joined, "../")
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

func checkProtected(changes []change, protected []contract.RelPath) error {
	for _, c := range changes {
		if protectedMatch(protected, c.components) {
			return refuse(contract.FailureClassPermissionViolation, "protected", c.path)
		}
	}
	return nil
}

// protectedMatch reports whether any prefix of components, at any depth, matches a protected
// entry: a nested match (a protected directory holding the changed path) refuses the same as a
// direct one.
func protectedMatch(protected []contract.RelPath, components []string) bool {
	for k := 1; k <= len(components); k++ {
		if MatchesAnyProtected(protected, components[:k]) {
			return true
		}
	}
	return false
}

// readItems reads every added or changed file's bytes and link target by fd, without following a
// link, size rechecked against what classify saw; builds the one ItemPath and ItemMessage items.
func readItems(changes []change, req Request) ([]Item, error) {
	var items []Item
	var paths []string
	for _, c := range changes {
		paths = append(paths, c.path)
		switch c.kind {
		case 'f':
			data, err := readRegular(filepath.Join(req.Workspace, filepath.FromSlash(c.path)), c.size)
			if err != nil {
				return nil, err
			}
			items = append(items, Item{Kind: ItemContent, Path: c.path, Data: data})
		case 'l':
			items = append(items, Item{Kind: ItemLinkTarget, Path: c.path, Data: []byte(c.target)})
		}
	}
	items = append(items, Item{Kind: ItemPath, Data: []byte(strings.Join(paths, "\n"))})
	items = append(items, Item{Kind: ItemMessage, Data: []byte(req.Message)})
	return items, nil
}

// readRegular reads full by fd, never following a link at its final component, failing if its
// size no longer matches wantSize.
func readRegular(full string, wantSize int64) ([]byte, error) {
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("harvest: %s: %w", full, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("harvest: %s: %w", full, err)
	}
	if info.Size() != wantSize {
		return nil, fmt.Errorf("harvest: %s changed size during the harvest", full)
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, fmt.Errorf("harvest: %s: %w", full, err)
	}
	return data, nil
}

// commit adds every change to the scratch index and writes the tree, the commit and the out ref,
// skipping the write for an unchanged tree unless req.RequireChange refuses it.
func commit(ctx context.Context, g gitRunner, req Request, changes []change) (*Output, error) {
	if _, err := g.run(ctx, "add", "--all", "--", ".", ownerPathspec); err != nil {
		return nil, fmt.Errorf("harvest: add: %w", err)
	}
	treeRaw, err := g.run(ctx, "write-tree")
	if err != nil {
		return nil, fmt.Errorf("harvest: write-tree: %w", err)
	}
	tree := contract.GitSHA(strings.TrimSpace(string(treeRaw)))
	baseTreeRaw, err := g.run(ctx, "rev-parse", string(req.Base)+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("harvest: base tree: %w", err)
	}
	if tree == contract.GitSHA(strings.TrimSpace(string(baseTreeRaw))) {
		if req.RequireChange {
			return nil, refuseHarvest("no_change", "")
		}
		return nil, nil
	}
	ref := "refs/faro/out/" + strings.ReplaceAll(string(req.Run), "-", "")
	commitEnv := append([]string{}, g.env...)
	stamp := fmt.Sprintf("@%d +0000", req.When.Unix())
	commitEnv = append(commitEnv,
		"GIT_AUTHOR_NAME="+req.Author.Name, "GIT_AUTHOR_EMAIL="+req.Author.Email, "GIT_AUTHOR_DATE="+stamp,
		"GIT_COMMITTER_NAME="+req.Author.Name, "GIT_COMMITTER_EMAIL="+req.Author.Email, "GIT_COMMITTER_DATE="+stamp,
	)
	commitRaw, err := gitx.Run(ctx, gitx.Options{Timeout: req.GitTimeout, Env: commitEnv}, req.Workspace,
		"--git-dir="+filepath.Join(req.Clone, ".git"), "commit-tree", string(tree), "-p", string(req.Base), "-m", req.Message)
	if err != nil {
		return nil, fmt.Errorf("harvest: commit-tree: %w", err)
	}
	commitSHA := contract.GitSHA(strings.TrimSpace(string(commitRaw)))
	zero := strings.Repeat("0", 40)
	if _, err := g.run(ctx, "update-ref", ref, string(commitSHA), zero); err != nil {
		return nil, fmt.Errorf("harvest: update-ref: %w", err)
	}
	return &Output{Commit: commitSHA, Tree: tree, Ref: ref}, nil
}
