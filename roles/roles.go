// Package roles loads and validates agent-skills role manifests and ordered
// instruction bytes from a pinned git commit together with [roles.<id>] config bridges.
package roles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"gopkg.in/yaml.v3"
)

// Set holds validated roles loaded from a single resolved agent-skills commit.
type Set struct {
	Commit string
	roles  map[string]Role
}

// Role is one validated role's ordered instruction bytes paired with its config
// bridge and the names of the skills its manifest selects.
type Role struct {
	Instructions []byte
	Bridge       contract.RoleBridge
	Skills       []string
}

type strictString string

func (s *strictString) UnmarshalYAML(v *yaml.Node) error {
	if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
		return fmt.Errorf("expected string scalar, got %s", v.Tag)
	}
	*s = strictString(v.Value)
	return nil
}

// instructionList checks every sequence element itself: yaml.v3 silently drops a
// null element when it decodes into a plain slice.
type instructionList []strictString

func (l *instructionList) UnmarshalYAML(v *yaml.Node) error {
	if v.Kind != yaml.SequenceNode {
		return fmt.Errorf("expected a sequence, got %s", v.Tag)
	}
	for i, item := range v.Content {
		if item.Kind == yaml.AliasNode {
			item = item.Alias
		}
		var s strictString
		if err := s.UnmarshalYAML(item); err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
		*l = append(*l, s)
	}
	return nil
}

type roleManifest struct {
	Version      strictString    `yaml:"version"`
	ID           strictString    `yaml:"id"`
	Status       strictString    `yaml:"status"`
	Description  strictString    `yaml:"description"`
	Instructions instructionList `yaml:"instructions"`
	Skills       []strictString  `yaml:"skills"`
}

// Load resolves ref to a commit in cfg.AgentSkills.Path and validates every
// configured role's manifest and instruction blobs at that commit. A caller
// that prepares one job's own role at its own pinned commit uses LoadRole
// instead, never this: a job pinned to an older commit must not fail over a
// role config.toml named only later.
func Load(ctx context.Context, cfg contract.Config, ref string) (Set, error) {
	repo, gitCtx, cancel, err := loadInputs(ctx, cfg, ref)
	if err != nil {
		return Set{}, err
	}
	defer cancel()

	commit, err := resolveCommit(gitCtx, repo, ref)
	if err != nil {
		return Set{}, err
	}

	loaded := make(map[string]Role, len(cfg.Roles))
	for _, roleID := range slices.Sorted(maps.Keys(cfg.Roles)) {
		if !validRoleSegment(roleID) {
			return Set{}, fmt.Errorf("roles: invalid role id %q", roleID)
		}
		instr, skills, err := loadOneRole(gitCtx, repo, commit, roleID)
		if err != nil {
			return Set{}, err
		}
		loaded[roleID] = Role{
			Instructions: instr,
			Bridge:       cloneBridge(cfg.Roles[roleID]),
			Skills:       skills,
		}
	}
	return Set{Commit: commit, roles: loaded}, nil
}

// LoadRole resolves ref to a commit in cfg.AgentSkills.Path and validates and
// returns only roleID's own manifest and instruction blobs there, together
// with the resolved commit InstallSkills must install its skills at: never
// another configured role's, so a pending job still prepares at the commit
// its report recorded regardless of a role config.toml names only later.
func LoadRole(ctx context.Context, cfg contract.Config, ref, roleID, workType string) (Role, string, error) {
	repo, gitCtx, cancel, err := loadInputs(ctx, cfg, ref)
	if err != nil {
		return Role{}, "", err
	}
	defer cancel()

	bridge, ok := cfg.Roles[roleID]
	if !ok {
		return Role{}, "", fmt.Errorf("roles: unknown or unconfigured role %q", roleID)
	}
	if !validRoleSegment(roleID) {
		return Role{}, "", fmt.Errorf("roles: invalid role id %q", roleID)
	}
	if !slices.Contains(bridge.WorkTypes, contract.Key(workType)) {
		return Role{}, "", fmt.Errorf("roles: role %q is not compatible with work type %q", roleID, workType)
	}
	commit, err := resolveCommit(gitCtx, repo, ref)
	if err != nil {
		return Role{}, "", err
	}
	instr, skills, err := loadOneRole(gitCtx, repo, commit, roleID)
	if err != nil {
		return Role{}, "", err
	}
	return Role{Instructions: instr, Bridge: cloneBridge(bridge), Skills: skills}, commit, nil
}

// loadInputs validates cfg and ref shared by Load and LoadRole, and returns
// the bounded context every git call under ref makes.
func loadInputs(ctx context.Context, cfg contract.Config, ref string) (repo string, gitCtx context.Context, cancel context.CancelFunc, err error) {
	if cfg.Timeouts.GitS <= 0 {
		return "", nil, nil, errors.New("roles: invalid timeouts.git_s")
	}
	if !validGitRef(ref) {
		return "", nil, nil, fmt.Errorf("roles: invalid git ref %q", ref)
	}
	repo = string(cfg.AgentSkills.Path)
	if repo == "" || !filepath.IsAbs(repo) {
		return "", nil, nil, fmt.Errorf("roles: invalid agent_skills.path %q", repo)
	}
	gitCtx, cancel = context.WithTimeout(ctx, time.Duration(cfg.Timeouts.GitS)*time.Second)
	return repo, gitCtx, cancel, nil
}

// For returns a defensive copy of the validated role if id is configured and
// compatible with workType.
func (s Set) For(id, workType string) (Role, error) {
	r, ok := s.roles[id]
	if !ok {
		return Role{}, fmt.Errorf("roles: unknown or unconfigured role %q", id)
	}
	if !slices.Contains(r.Bridge.WorkTypes, contract.Key(workType)) {
		return Role{}, fmt.Errorf("roles: role %q is not compatible with work type %q", id, workType)
	}
	return Role{
		Instructions: bytes.Clone(r.Instructions),
		Bridge:       cloneBridge(r.Bridge),
		Skills:       slices.Clone(r.Skills),
	}, nil
}

func loadOneRole(ctx context.Context, repo, commit, roleID string) ([]byte, []string, error) {
	manifestPath := path.Join("roles", roleID, "role.yaml")
	raw, err := readGitBlob(ctx, repo, commit, manifestPath)
	if err != nil {
		return nil, nil, fmt.Errorf("roles: read %s at %s: %w", manifestPath, commit, err)
	}
	manifest, err := decodeManifest(raw, roleID)
	if err != nil {
		return nil, nil, fmt.Errorf("roles: %s: %w", manifestPath, err)
	}
	var buf bytes.Buffer
	for i, instr := range manifest.Instructions {
		repoRel, err := resolveInstructionPath(roleID, string(instr))
		if err != nil {
			return nil, nil, fmt.Errorf("roles: %s instruction[%d]: %w", roleID, i, err)
		}
		if err := requireRegularFile(ctx, repo, commit, repoRel); err != nil {
			return nil, nil, fmt.Errorf("roles: %s instruction %q (%s): %w", roleID, instr, repoRel, err)
		}
		body, err := readGitBlob(ctx, repo, commit, repoRel)
		if err != nil {
			return nil, nil, fmt.Errorf("roles: %s read instruction %q (%s): %w", roleID, instr, repoRel, err)
		}
		if buf.Len() > 0 && !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
			buf.WriteByte('\n')
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.Write(body)
	}
	skills := make([]string, 0, len(manifest.Skills))
	for _, s := range manifest.Skills {
		skills = append(skills, string(s))
	}
	return buf.Bytes(), skills, nil
}

func decodeManifest(raw []byte, wantID string) (roleManifest, error) {
	var m roleManifest
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return roleManifest{}, fmt.Errorf("decode yaml: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return roleManifest{}, errors.New("unexpected trailing YAML document")
	}
	if m.Version != "1" {
		return roleManifest{}, fmt.Errorf("unsupported version %q", m.Version)
	}
	if string(m.ID) != wantID {
		return roleManifest{}, fmt.Errorf("manifest id %q does not match role %q", m.ID, wantID)
	}
	if m.Status != "active" {
		return roleManifest{}, fmt.Errorf("manifest status %q is not active", m.Status)
	}
	if len(m.Instructions) == 0 {
		return roleManifest{}, errors.New("instructions must not be empty")
	}
	return m, nil
}

func resolveInstructionPath(roleID, rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return "", fmt.Errorf("invalid instruction path %q", rel)
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute instruction path %q is forbidden", rel)
	}
	cleaned := path.Clean(path.Join("roles", roleID, rel))
	if cleaned == "" || cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("instruction path %q escapes repository root", rel)
	}
	return cleaned, nil
}

func resolveCommit(ctx context.Context, repo, ref string) (string, error) {
	out, err := runGit(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("roles: resolve ref %q: %w", ref, err)
	}
	commit := strings.TrimSpace(string(out))
	if !isLowerHex40(commit) {
		return "", fmt.Errorf("roles: resolved commit %q is not a 40-char hex SHA", commit)
	}
	return commit, nil
}

// requireRegularFile rejects every pinned tree entry but a regular file. Git
// stores a symlink as a blob holding its target path, which cat-file would
// return as if it were the instruction text.
func requireRegularFile(ctx context.Context, repo, commit, repoPath string) error {
	out, err := runGit(ctx, repo, "ls-tree", "-z", "--full-tree", commit, "--", repoPath)
	if err != nil {
		return err
	}
	meta, name, _ := strings.Cut(string(out), "\t")
	regular := strings.HasPrefix(meta, "100644 blob ") || strings.HasPrefix(meta, "100755 blob ")
	if !regular || name != repoPath+"\x00" {
		return errors.New("not a regular file in the pinned tree")
	}
	return nil
}

func readGitBlob(ctx context.Context, repo, commit, repoPath string) ([]byte, error) {
	return runGit(ctx, repo, "cat-file", "blob", commit+":"+repoPath)
}

func runGit(ctx context.Context, repo string, args ...string) ([]byte, error) {
	// Replacement refs would substitute other bytes under a pinned SHA.
	fullArgs := append([]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := osexec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = repo
	cmd.Env = isolatedGitEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

func isolatedGitEnv(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") || strings.HasPrefix(kv, "GIT_CONFIG_NOSYSTEM=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}

func validGitRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	for i := range len(ref) {
		if ref[i] <= 0x20 || ref[i] == 0x7f {
			return false
		}
	}
	return true
}

func validRoleSegment(id string) bool {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return false
	}
	for i := range len(id) {
		if id[i] <= 0x20 || id[i] == 0x7f {
			return false
		}
	}
	return true
}

func isLowerHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func cloneBridge(b contract.RoleBridge) contract.RoleBridge {
	out := contract.RoleBridge{
		PermissionCeiling: slices.Clone(b.PermissionCeiling),
		WorkTypes:         slices.Clone(b.WorkTypes),
	}
	if b.DefaultModel != nil {
		dm := *b.DefaultModel
		out.DefaultModel = &dm
	}
	if b.Image != nil {
		img := *b.Image
		out.Image = &img
	}
	return out
}
