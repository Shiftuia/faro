package roles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// skillEntry is one root registry entry: where a skill's tree lives in the
// agent-skills repo, and the name it installs under.
type skillEntry struct {
	Source strictString `yaml:"source"`
	Target strictString `yaml:"target"`
}

type skillsManifest struct {
	Version strictString          `yaml:"version"`
	Skills  map[string]skillEntry `yaml:"skills"`
}

// InstallSkills copies every file of each of role's selected skills into
// dest's `.claude/skills`, read from commit's root `skills.yaml` registry
// rather than any later or locally edited working tree: a role names skills
// by the same id the registry keys them under.
func InstallSkills(ctx context.Context, repo, commit string, role Role, dest string) error {
	if len(role.Skills) == 0 {
		return nil
	}
	raw, err := readGitBlob(ctx, repo, commit, "skills.yaml")
	if err != nil {
		return fmt.Errorf("roles: read skills.yaml at %s: %w", commit, err)
	}
	registry, err := decodeSkillsManifest(raw)
	if err != nil {
		return fmt.Errorf("roles: skills.yaml: %w", err)
	}
	skillsRoot := filepath.Join(dest, ".claude", "skills")
	for _, name := range role.Skills {
		entry, ok := registry.Skills[name]
		if !ok {
			return fmt.Errorf("roles: skill %q is not in the skills.yaml registry", name)
		}
		source, ok := strings.CutPrefix(string(entry.Source), "repo:")
		if !ok {
			return fmt.Errorf("roles: skill %q source %q is not repo:<path>", name, entry.Source)
		}
		source = path.Clean(source)
		if source == "" || source == "." || source == ".." || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "../") {
			return fmt.Errorf("roles: skill %q source %q escapes the repository root", name, entry.Source)
		}
		if !validRoleSegment(string(entry.Target)) {
			return fmt.Errorf("roles: skill %q target %q is invalid", name, entry.Target)
		}
		if err := copyPinnedTree(ctx, repo, commit, source, filepath.Join(skillsRoot, string(entry.Target))); err != nil {
			return fmt.Errorf("roles: install skill %q: %w", name, err)
		}
	}
	return nil
}

// copyPinnedTree copies every regular file git tracks under source at commit
// into destDir, recreating its own relative layout: a symlink or any other
// non-regular entry refuses the whole install rather than silently omitting
// trusted content (INV-3).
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
		if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(destPath, body, 0o600); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("no files under %s at %s", source, commit)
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
