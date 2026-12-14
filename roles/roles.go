// Package roles reads agent-skills role manifests, their bridges and ordered instruction bytes at a git
// commit, and keeps faro's clone of agent-skills current (Source).
package roles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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

// Role is one validated role's ordered instruction bytes paired with the bridge of its role.yaml and the
// names of the skills its manifest selects.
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
	// The bridge keys.
	WorkTypes         instructionList `yaml:"work_types"`
	PermissionCeiling instructionList `yaml:"permission_ceiling"`
	DefaultModel      *defaultModel   `yaml:"default_model"`
	Image             *strictString   `yaml:"image"`
}

type defaultModel struct {
	CLI    strictString `yaml:"cli"`
	Model  strictString `yaml:"model"`
	Effort strictString `yaml:"effort"`
}

// LoadRole resolves ref to a commit in cfg.AgentSkills.Path and validates and returns roleID's own manifest,
// bridge and instruction blobs there, together with the resolved commit InstallSkills must install its skills
// at: a pending job prepares at the commit it recorded, whatever main holds now. The role is refused when it
// does not serve workType or asks for rw outside cfg.Roles.RwAllowed.
func LoadRole(ctx context.Context, cfg contract.Config, ref, roleID, workType string) (Role, string, error) {
	repo, err := checkInputs(cfg, ref)
	if err != nil {
		return Role{}, "", err
	}
	gitCtx, cancel := gitBound(ctx, cfg)
	defer cancel()

	if !validRoleSegment(roleID) {
		return Role{}, "", fmt.Errorf("roles: invalid role id %q", roleID)
	}
	commit, err := resolveCommit(gitCtx, repo, ref)
	if err != nil {
		return Role{}, "", err
	}
	manifest, err := readManifest(gitCtx, repo, commit, roleID)
	if err != nil {
		return Role{}, "", err
	}
	bridge := manifest.bridge()
	if !slices.Contains(bridge.WorkTypes, contract.Key(workType)) {
		return Role{}, "", fmt.Errorf("roles: role %q is not compatible with work type %q", roleID, workType)
	}
	if why := cfg.Roles.RwRefusal(roleID, bridge.PermissionCeiling); why != "" {
		return Role{}, "", errors.New("roles: " + why)
	}
	instr, err := loadInstructions(gitCtx, repo, commit, roleID, manifest)
	if err != nil {
		return Role{}, "", err
	}
	skills := make([]string, 0, len(manifest.Skills))
	for _, s := range manifest.Skills {
		skills = append(skills, string(s))
	}
	return Role{Instructions: instr, Bridge: bridge, Skills: skills}, commit, nil
}

// checkInputs validates cfg and ref and returns the clone's path.
func checkInputs(cfg contract.Config, ref string) (string, error) {
	if cfg.Timeouts.GitS <= 0 {
		return "", errors.New("roles: invalid timeouts.git_s")
	}
	if !validGitRef(ref) {
		return "", fmt.Errorf("roles: invalid git ref %q", ref)
	}
	repo := string(cfg.AgentSkills.Path)
	if repo == "" || !filepath.IsAbs(repo) {
		return "", fmt.Errorf("roles: invalid agent_skills.path %q", repo)
	}
	return repo, nil
}

// gitBound bounds the local git calls under one ref by timeouts.git_s.
func gitBound(ctx context.Context, cfg contract.Config) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Duration(cfg.Timeouts.GitS)*time.Second)
}

// CheckRef is whether agent_skills.ref resolves in the clone as it stands: no fetch, no role read and no log, so
// faro config validate stays read-only and offline.
func CheckRef(ctx context.Context, cfg contract.Config) error {
	ref := string(cfg.AgentSkills.Ref)
	repo, err := checkInputs(cfg, ref)
	if err != nil {
		return err
	}
	gitCtx, cancel := gitBound(ctx, cfg)
	defer cancel()
	_, err = resolveRef(gitCtx, repo, ref)
	return err
}

// readManifest reads and validates roles/<roleID>/role.yaml at commit.
func readManifest(ctx context.Context, repo, commit, roleID string) (roleManifest, error) {
	manifestPath := path.Join("roles", roleID, "role.yaml")
	raw, err := readGitBlob(ctx, repo, commit, manifestPath)
	if err != nil {
		return roleManifest{}, fmt.Errorf("roles: read %s at %s: %w", manifestPath, commit, err)
	}
	manifest, err := decodeManifest(raw, roleID)
	if err != nil {
		return roleManifest{}, fmt.Errorf("roles: %s: %w", manifestPath, err)
	}
	return manifest, nil
}

// bridge is the role's bridge, built from decodeManifest's validated keys.
func (m roleManifest) bridge() contract.RoleBridge {
	b := contract.RoleBridge{
		WorkTypes:         make([]contract.Key, 0, len(m.WorkTypes)),
		PermissionCeiling: make([]contract.Permission, 0, len(m.PermissionCeiling)),
	}
	for _, wt := range m.WorkTypes {
		b.WorkTypes = append(b.WorkTypes, contract.Key(wt))
	}
	for _, p := range m.PermissionCeiling {
		b.PermissionCeiling = append(b.PermissionCeiling, contract.Permission(p))
	}
	if m.DefaultModel != nil {
		dm := m.DefaultModel
		b.DefaultModel = &contract.Candidate{CLI: contract.CLI(dm.CLI), Model: contract.Key(dm.Model), Effort: contract.Effort(dm.Effort)}
	}
	if m.Image != nil {
		img := contract.Key(*m.Image)
		b.Image = &img
	}
	return b
}

func loadInstructions(ctx context.Context, repo, commit, roleID string, manifest roleManifest) ([]byte, error) {
	var buf bytes.Buffer
	for i, instr := range manifest.Instructions {
		repoRel, err := resolveInstructionPath(roleID, string(instr))
		if err != nil {
			return nil, fmt.Errorf("roles: %s instruction[%d]: %w", roleID, i, err)
		}
		if err := requireRegularFile(ctx, repo, commit, repoRel); err != nil {
			return nil, fmt.Errorf("roles: %s instruction %q (%s): %w", roleID, instr, repoRel, err)
		}
		body, err := readGitBlob(ctx, repo, commit, repoRel)
		if err != nil {
			return nil, fmt.Errorf("roles: %s read instruction %q (%s): %w", roleID, instr, repoRel, err)
		}
		if buf.Len() > 0 && !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
			buf.WriteByte('\n')
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.Write(body)
	}
	return buf.Bytes(), nil
}

func decodeManifest(raw []byte, wantID string) (roleManifest, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err == nil {
		if key := nullBridgeKey(&doc); key != "" {
			return roleManifest{}, fmt.Errorf("%s must be absent, not null", key)
		}
	}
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
	if err := m.checkBridge(); err != nil {
		return roleManifest{}, err
	}
	return m, nil
}

// nullBridgeKey is an optional bridge key the document sets to null: yaml.v3 reads that as absent, which would
// hide a role.yaml that meant a default model or an image and wrote none.
func nullBridgeKey(doc *yaml.Node) string {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return ""
	}
	pairs := doc.Content[0].Content
	for i := 0; i+1 < len(pairs); i += 2 {
		if (pairs[i].Value == "default_model" || pairs[i].Value == "image") && pairs[i+1].Tag == "!!null" {
			return pairs[i].Value
		}
	}
	return ""
}

// checkBridge requires the keys a role's bridge is made of: the work types it serves and its permission
// ceiling, never empty or repeated, and a default model that names a cli, a model and a known effort.
func (m roleManifest) checkBridge() error {
	if len(m.WorkTypes) == 0 || len(m.PermissionCeiling) == 0 {
		return errors.New("work_types and permission_ceiling must not be empty")
	}
	seen := map[strictString]bool{}
	for _, wt := range m.WorkTypes {
		if !validRoleSegment(string(wt)) || seen[wt] {
			return fmt.Errorf("work_types: invalid or repeated work type %q", wt)
		}
		seen[wt] = true
	}
	clear(seen)
	for _, p := range m.PermissionCeiling {
		switch contract.Permission(p) {
		case contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb:
		default:
			return fmt.Errorf("permission_ceiling: unknown permission %q", p)
		}
		if seen[p] {
			return fmt.Errorf("permission_ceiling: repeated permission %q", p)
		}
		seen[p] = true
	}
	if m.Image != nil && !validRoleSegment(string(*m.Image)) {
		return fmt.Errorf("image: invalid key %q", *m.Image)
	}
	if dm := m.DefaultModel; dm != nil && (dm.CLI == "" || dm.Model == "" ||
		!slices.Contains(contract.KnownEffortValues, contract.Effort(dm.Effort))) {
		return errors.New("default_model must name a cli, a model and a known effort")
	}
	return nil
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
