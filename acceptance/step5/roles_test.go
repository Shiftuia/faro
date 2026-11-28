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
id: dev
status: active
description: Research role
instructions:
  - ../shared/charter.md
  - instructions.md
skills:
  - research-notes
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
	repo := t.TempDir()
	git(t, repo, "init", "--quiet", "-b", "main")
	writeFile(t, filepath.Join(repo, "roles/dev/role.yaml"), manifest)
	writeFile(t, filepath.Join(repo, "roles/unconfigured/role.yaml"), strings.Replace(manifest, "id: dev", "id: unconfigured", 1))
	writeFile(t, filepath.Join(repo, "roles/unconfigured/instructions.md"), "Unconfigured role.\n")
	writeFile(t, filepath.Join(repo, "roles/shared/charter.md"), "Read primary sources.\n")
	writeFile(t, filepath.Join(repo, "roles/dev/instructions.md"), "Report exact units.\n")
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

func TestRolesAtAppliedCommit(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	initial, err := roles.Load(t.Context(), cfg, string(cfg.AgentSkills.Ref))
	check(t, err)
	equal(t, string(initial.Commit), pin)

	writeFile(t, filepath.Join(repo, "roles/dev/role.yaml"), strings.Replace(manifest, "instructions.md", "replacement.md", 1))
	writeFile(t, filepath.Join(repo, "roles/dev/replacement.md"), "Use the new branch.\n")
	writeFile(t, filepath.Join(repo, "roles/dev/instructions.md"), "Moved branch bytes.\n")
	branch := commitRoles(t, repo)
	writeFile(t, filepath.Join(repo, "roles/dev/instructions.md"), "Dirty checkout bytes.\n")
	pinned, err := roles.Load(t.Context(), cfg, pin)
	check(t, err)
	equal(t, string(pinned.Commit), pin)
	role, err := pinned.For("dev", "research")
	check(t, err)
	body := string(role.Instructions)
	first, second := strings.Index(body, "Read primary sources."), strings.Index(body, "Report exact units.")
	if first < 0 || second <= first || strings.Contains(body, "branch") || strings.Contains(body, "Dirty") {
		t.Errorf("instruction bytes at pin = %q", body)
	}
	if !slices.Equal(role.Bridge.PermissionCeiling, []contract.Permission{"ro"}) ||
		role.Bridge.DefaultModel == nil || role.Bridge.DefaultModel.Model != "opus" ||
		!slices.Equal(role.Bridge.WorkTypes, []contract.Key{"research"}) {
		t.Errorf("role bridge = %+v", role.Bridge)
	}
	if _, err := pinned.For("unconfigured", "research"); err == nil {
		t.Error("accepted manifest without a config bridge")
	}
	if _, err := pinned.For("unknown", "research"); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := pinned.For("dev", "incompatible"); err == nil {
		t.Error("incompatible work type accepted")
	}
	moved, err := roles.Load(t.Context(), cfg, string(cfg.AgentSkills.Ref))
	check(t, err)
	equal(t, string(moved.Commit), branch)
	newRole, err := moved.For("dev", "research")
	check(t, err)
	if !strings.Contains(string(newRole.Instructions), "Use the new branch.") {
		t.Errorf("moved ref instructions = %q", newRole.Instructions)
	}
	oldRole, err := pinned.For("dev", "research")
	check(t, err)
	equal(t, string(oldRole.Instructions), body)
}

func TestRoleManifestValidationAtLoad(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	if _, err := roles.Load(t.Context(), cfg, pin); err != nil {
		t.Fatal(err)
	}
	if _, err := roles.Load(t.Context(), cfg, strings.Repeat("0", 40)); err == nil {
		t.Error("accepted missing commit")
	}
	for _, v := range []struct{ name, body string }{
		{"invalid YAML", "instructions: [\n"}, {"wrong id", strings.Replace(manifest, "id: dev", "id: someone", 1)},
		{"missing instruction", strings.Replace(manifest, "instructions.md", "missing.md", 1)},
		{"invalid instruction type", strings.Replace(manifest, "  - ../shared/charter.md\n  - instructions.md", "  42", 1)},
	} {
		t.Run(v.name, func(t *testing.T) {
			writeFile(t, filepath.Join(repo, "roles/dev/role.yaml"), v.body)
			bad := commitRoles(t, repo)
			if _, err := roles.Load(t.Context(), cfg, bad); err == nil {
				t.Fatal("invalid manifest accepted at load")
			}
		})
	}
	cfg.Roles["missing"] = cfg.Roles["dev"]
	if _, err := roles.Load(t.Context(), cfg, pin); err == nil {
		t.Error("configured role with missing manifest accepted")
	}
}
