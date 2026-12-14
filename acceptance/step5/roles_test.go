package step5_test

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
)

const manifest = `version: "1"
id: research
status: active
description: Research role
instructions:
  - ../shared/charter.md
  - instructions.md
skills:
  - research-notes
work_types: [research]
permission_ceiling: [ro]
default_model: {cli: subscription, model: opus, effort: high}
`

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := osexec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Faro", "-c", "user.email=faro@example.invalid"}, args...)...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func skillsRepo(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "agent-skills")
	check(t, os.Mkdir(repo, 0700))
	git(t, repo, "init", "--quiet", "-b", "main")
	writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), manifest)
	writeFile(t, filepath.Join(repo, "roles/unconfigured/role.yaml"), strings.Replace(manifest, "id: research", "id: unconfigured", 1))
	writeFile(t, filepath.Join(repo, "roles/unconfigured/instructions.md"), "Unconfigured role.\n")
	writeFile(t, filepath.Join(repo, "roles/shared/charter.md"), "Read primary sources.\n")
	writeFile(t, filepath.Join(repo, "roles/research/instructions.md"), "Report exact units.\n")
	writeFile(t, filepath.Join(repo, "skills.yaml"), `version: "1"
skills:
  research-notes:
    source: repo:shared/research-notes
    target: research/research-notes
`)
	writeFile(t, filepath.Join(repo, "shared/research-notes/SKILL.md"), "---\nname: research-notes\ndescription: Record evidence\n---\n")
	return repo, commitRoles(t, repo)
}

func commitRoles(t *testing.T, repo string) string {
	t.Helper()
	git(t, repo, "add", "--all")
	git(t, repo, "commit", "--quiet", "-m", "role fixture")
	return git(t, repo, "rev-parse", "HEAD")
}

// loadRole is roles.LoadRole as the worker's prepare calls it: roleID for workType at ref.
func loadRole(t *testing.T, cfg contract.Config, ref, roleID, workType string) (roles.Role, string, error) {
	t.Helper()
	return roles.LoadRole(t.Context(), cfg, ref, roleID, workType)
}

// A role is read at the commit its job records, its bridge from its own role.yaml there: a later commit and a dirty
// checkout change nothing at the pin, a role faro's config never names loads, and the later commit reads its own
// bytes.
func TestRolesAtAppliedCommit(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	_, initial, err := loadRole(t, cfg, pin, "research", "research")
	check(t, err)
	equal(t, initial, pin)

	writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), strings.Replace(strings.Replace(manifest,
		"instructions.md", "replacement.md", 1), "model: opus", "model: sonnet", 1))
	writeFile(t, filepath.Join(repo, "roles/research/replacement.md"), "Use the new branch.\n")
	writeFile(t, filepath.Join(repo, "roles/research/instructions.md"), "Moved branch bytes.\n")
	branch := commitRoles(t, repo)
	writeFile(t, filepath.Join(repo, "roles/research/instructions.md"), "Dirty checkout bytes.\n")
	role, commit, err := loadRole(t, cfg, pin, "research", "research")
	check(t, err)
	equal(t, commit, pin)
	body := string(role.Instructions)
	first, second := strings.Index(body, "Read primary sources."), strings.Index(body, "Report exact units.")
	if first < 0 || second <= first || strings.Contains(body, "branch") || strings.Contains(body, "Dirty") {
		t.Fatalf("instruction bytes at pin = %q", body)
	}
	if !slices.Equal(role.Bridge.PermissionCeiling, []contract.Permission{"ro"}) ||
		role.Bridge.DefaultModel == nil || role.Bridge.DefaultModel.Model != "opus" ||
		!slices.Equal(role.Bridge.WorkTypes, []contract.Key{"research"}) || role.Bridge.Image != nil {
		t.Fatalf("role bridge at pin = %+v", role.Bridge)
	}
	if _, _, err := loadRole(t, cfg, pin, "unconfigured", "research"); err != nil {
		t.Errorf("a role only agent-skills names was refused: %v", err)
	}
	if _, _, err := loadRole(t, cfg, pin, "unknown", "research"); err == nil {
		t.Error("unknown role accepted")
	}
	if _, _, err := loadRole(t, cfg, pin, "research", "incompatible"); err == nil {
		t.Error("incompatible work type accepted")
	}
	moved, commit, err := loadRole(t, cfg, branch, "research", "research")
	check(t, err)
	equal(t, commit, branch)
	if !strings.Contains(string(moved.Instructions), "Use the new branch.") || moved.Bridge.DefaultModel == nil ||
		moved.Bridge.DefaultModel.Model != "sonnet" {
		t.Errorf("moved ref role = %q %+v", moved.Instructions, moved.Bridge)
	}
}

// A manifest breaking a rule, its bridge keys included, fails the role's load; so does a commit or a role with
// no manifest.
func TestRoleManifestValidationAtLoad(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	if _, _, err := loadRole(t, cfg, pin, "research", "research"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadRole(t, cfg, strings.Repeat("0", 40), "research", "research"); err == nil {
		t.Error("accepted missing commit")
	}
	outside := filepath.Join(filepath.Dir(repo), "outside.md")
	writeFile(t, outside, "This file exists outside the repository.")
	for _, v := range []struct{ name, body string }{
		{"parent escape", strings.Replace(manifest, "instructions.md", "../../../outside.md", 1)},
		{"absolute path", strings.Replace(manifest, "instructions.md", outside, 1)},
		{"unknown key", manifest + "extra: 1\n"},
		{"inactive", strings.Replace(manifest, "status: active", "status: deprecated", 1)},
		{"empty instructions", strings.Replace(manifest, "instructions:\n  - ../shared/charter.md\n  - instructions.md", "instructions: []", 1)},
		{"invalid YAML", "instructions: [\n"}, {"wrong id", strings.Replace(manifest, "id: research", "id: someone", 1)},
		{"missing instruction", strings.Replace(manifest, "instructions.md", "missing.md", 1)},
		{"invalid instruction type", strings.Replace(manifest, "  - ../shared/charter.md\n  - instructions.md", "  42", 1)},
		{"no work_types", strings.Replace(manifest, "work_types: [research]\n", "", 1)},
		{"empty work_types", strings.Replace(manifest, "work_types: [research]", "work_types: []", 1)},
		{"no permission_ceiling", strings.Replace(manifest, "permission_ceiling: [ro]\n", "", 1)},
		{"unknown permission", strings.Replace(manifest, "permission_ceiling: [ro]", "permission_ceiling: [admin]", 1)},
		{"null default_model", strings.Replace(manifest, "default_model: {cli: subscription, model: opus, effort: high}", "default_model: null", 1)},
		{"partial default_model", strings.Replace(manifest, ", effort: high}", "}", 1)},
		{"image list", manifest + "image: [video]\n"},
	} {
		t.Run(v.name, func(t *testing.T) {
			writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), v.body)
			bad := commitRoles(t, repo)
			if _, _, err := loadRole(t, cfg, bad, "research", "research"); err == nil {
				t.Fatal("invalid manifest accepted at load")
			}
		})
	}
	if _, _, err := loadRole(t, cfg, pin, "missing", "research"); err == nil {
		t.Error("a role with no manifest accepted")
	}
}

// AC-1 (task 25813): rw stays the owner's. A role whose role.yaml holds rw in its ceiling is refused when its stage
// is prepared, naming the role and rw_allowed, until config's roles.rw_allowed lists it; then it loads with that
// ceiling.
func TestPrepareRefusesAnRwRoleOutsideRwAllowed(t *testing.T) {
	repo, _ := skillsRepo(t)
	writeFile(t, filepath.Join(repo, "roles/research/role.yaml"),
		strings.Replace(manifest, "permission_ceiling: [ro]", "permission_ceiling: [ro, rw]", 1))
	pin := commitRoles(t, repo)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	_, _, err = loadRole(t, cfg, pin, "research", "research")
	if err == nil || !strings.Contains(err.Error(), "rw_allowed") || !strings.Contains(err.Error(), "research") {
		t.Fatalf("an rw role outside rw_allowed loaded with %v, want a refusal naming research and rw_allowed", err)
	}
	cfg.Roles.RwAllowed = append(cfg.Roles.RwAllowed, "research")
	role, _, err := loadRole(t, cfg, pin, "research", "research")
	check(t, err)
	if !slices.Equal(role.Bridge.PermissionCeiling, []contract.Permission{"ro", "rw"}) {
		t.Errorf("allowed rw role ceiling = %v", role.Bridge.PermissionCeiling)
	}
}

func TestRoleInstructionEntries(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	_, _, err = loadRole(t, cfg, pin, "research", "research")
	check(t, err)

	t.Run("null", func(t *testing.T) {
		body := replace(t, manifest, "  - instructions.md\n", "  - instructions.md\n  - null\n")
		writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), body)
		pin := commitRoles(t, repo)
		if _, _, err := loadRole(t, cfg, pin, "research", "research"); err == nil {
			t.Fatal("role load accepted a null instruction entry")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), manifest)
		path := filepath.Join(repo, "roles/research/instructions.md")
		check(t, os.Remove(path))
		check(t, os.Symlink("../shared/charter.md", path))
		pin := commitRoles(t, repo)
		// Only the pinned tree contains the symlink.
		check(t, os.Remove(path))
		writeFile(t, path, "Report exact units.\n")
		if _, _, err := loadRole(t, cfg, pin, "research", "research"); err == nil {
			t.Fatal("role load accepted an instruction symlink in the pinned tree")
		}
	})
}
