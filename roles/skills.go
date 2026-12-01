package roles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// skillEntry is one root registry entry: where a skill's tree lives in the
// agent-skills repo. Target is decoded and validated non-empty, but, per
// K-91, InstallSkills installs under the registry key (the skill id)
// instead, never Target.
type skillEntry struct {
	Source strictString `yaml:"source"`
	Target strictString `yaml:"target"`
}

type skillsManifest struct {
	Version strictString          `yaml:"version"`
	Skills  map[string]skillEntry `yaml:"skills"`
}

// InstallSkills copies every file of each of role's selected skills into
// dest's `.claude/skills/<skill id>`, read from commit's root `skills.yaml`
// registry rather than any later or locally edited working tree: a role names
// skills by the same id the registry keys them under, which is also the
// directory Claude Code's own materializer installs that skill at, regardless
// of how many path segments the registry's own `target` names (K-91).
//
// Every directory on the way, dest itself included, is confirmed to be a real
// directory reached without crossing a symlink; dest's own `.claude` and
// `.claude/skills` may already exist, but a selected skill's own destination
// directory must not (K-92), since dest can be a workspace an untrusted
// checkout has already filled (INV-3).
func InstallSkills(ctx context.Context, repo, commit string, role Role, dest string) error {
	if len(role.Skills) == 0 {
		return nil
	}
	if err := confineRoot(dest); err != nil {
		return err
	}
	raw, err := readGitBlob(ctx, repo, commit, "skills.yaml")
	if err != nil {
		return fmt.Errorf("roles: read skills.yaml at %s: %w", commit, err)
	}
	registry, err := decodeSkillsManifest(raw)
	if err != nil {
		return fmt.Errorf("roles: skills.yaml: %w", err)
	}
	claudeDir := filepath.Join(dest, ".claude")
	if err := confineRealDir(claudeDir, true); err != nil {
		return err
	}
	skillsRoot := filepath.Join(claudeDir, "skills")
	if err := confineRealDir(skillsRoot, true); err != nil {
		return err
	}
	for _, name := range role.Skills {
		if !validRoleSegment(name) {
			return fmt.Errorf("roles: invalid skill id %q", name)
		}
		entry, ok := registry.Skills[name]
		if !ok {
			return fmt.Errorf("roles: skill %q is not in the skills.yaml registry", name)
		}
		if entry.Target == "" {
			return fmt.Errorf("roles: skill %q target is empty", name)
		}
		source, ok := strings.CutPrefix(string(entry.Source), "repo:")
		if !ok {
			return fmt.Errorf("roles: skill %q source %q is not repo:<path>", name, entry.Source)
		}
		source = path.Clean(source)
		if source == "" || source == "." || source == ".." || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "../") {
			return fmt.Errorf("roles: skill %q source %q escapes the repository root", name, entry.Source)
		}
		destDir := filepath.Join(skillsRoot, name)
		if err := confineFreshDir(destDir); err != nil {
			return fmt.Errorf("roles: install skill %q: %w", name, err)
		}
		if err := copyPinnedTree(ctx, repo, commit, source, destDir); err != nil {
			return fmt.Errorf("roles: install skill %q: %w", name, err)
		}
	}
	return nil
}

// confineRoot requires path to already exist as a real directory, never
// following a symlink there. path is cleaned first: os.Lstat on POSIX
// follows a symlink when the given path carries a trailing slash, which
// would let a symlinked workspace root pass unnoticed.
func confineRoot(path string) error {
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("roles: workspace %s: %w", path, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("roles: workspace %s is a symlink", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("roles: workspace %s is not a directory", path)
	}
	return nil
}

// confineRealDir requires path to be a real directory, neither a symlink nor
// any other non-directory entry, making it when it is missing and create is
// true. A pre-existing real directory is accepted: dest's `.claude` and
// `.claude/skills` are shared containers, not a single skill's own tree.
func confineRealDir(path string, create bool) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !create {
			return fmt.Errorf("roles: %s does not exist", path)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			return fmt.Errorf("roles: create %s: %w", path, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("roles: %s: %w", path, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("roles: %s is a symlink", path)
	case !info.IsDir():
		return fmt.Errorf("roles: %s is not a directory", path)
	default:
		return nil
	}
}

// confineFreshDir makes path as a new directory, refusing any entry already
// there, a symlink included, so a selected skill never lands on top of
// something an untrusted checkout left at its own name.
func confineFreshDir(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("roles: %s already exists", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("roles: %s: %w", path, err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		return fmt.Errorf("roles: create %s: %w", path, err)
	}
	return nil
}

// confinedMkdirAll makes every missing segment of dir below root, which the
// caller has already confirmed is a real directory it alone just created,
// never crossing a symlink and never accepting a non-directory in its place.
func confinedMkdirAll(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("roles: %s escapes %s", dir, root)
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if err := confineRealDir(cur, true); err != nil {
			return err
		}
	}
	return nil
}

// copyPinnedTree copies every regular file git tracks under source at commit
// into destDir, recreating its own relative layout: a symlink or any other
// non-regular entry refuses the whole install rather than silently omitting
// trusted content (INV-3). destDir was just made fresh by the caller, so every
// directory and file this writes below it is confined to a tree faro alone
// just created.
func copyPinnedTree(ctx context.Context, repo, commit, source, destDir string) error {
	out, err := runGit(ctx, repo, "ls-tree", "-r", "-z", "--full-tree", commit, "--", source)
	if err != nil {
		return err
	}
	found := false
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		meta, name, ok := bytes.Cut(entry, []byte("\t"))
		if !ok {
			return errors.New("malformed ls-tree entry")
		}
		fields := bytes.Fields(meta)
		if len(fields) != 3 {
			return errors.New("malformed ls-tree entry")
		}
		mode, kind := string(fields[0]), string(fields[1])
		if kind != "blob" || (mode != "100644" && mode != "100755") {
			return fmt.Errorf("%s is not a regular file in the pinned tree", name)
		}
		repoRel := string(name)
		rel, err := filepath.Rel(source, repoRel)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%s escapes its skill source", repoRel)
		}
		body, err := readGitBlob(ctx, repo, commit, repoRel)
		if err != nil {
			return err
		}
		destPath := filepath.Join(destDir, rel)
		if err := confinedMkdirAll(destDir, filepath.Dir(destPath)); err != nil {
			return err
		}
		if err := createRegularFile(destPath, body); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("no files under %s at %s", source, commit)
	}
	return nil
}

// createRegularFile writes a fresh file at path. O_EXCL makes the kernel
// refuse an existing entry there, a symlink included, regardless of what the
// symlink points to.
func createRegularFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("roles: create %s: %w", path, err)
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("roles: write %s: %w", path, errors.Join(werr, cerr))
	}
	if cerr != nil {
		return fmt.Errorf("roles: close %s: %w", path, cerr)
	}
	return nil
}

func decodeSkillsManifest(raw []byte) (skillsManifest, error) {
	var m skillsManifest
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return skillsManifest{}, fmt.Errorf("decode yaml: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return skillsManifest{}, errors.New("unexpected trailing YAML document")
	}
	if m.Version != "1" {
		return skillsManifest{}, fmt.Errorf("unsupported version %q", m.Version)
	}
	return m, nil
}
