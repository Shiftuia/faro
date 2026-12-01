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

func TestRolesAtAppliedCommit(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	initial, err := roles.Load(t.Context(), cfg, string(cfg.AgentSkills.Ref))
	check(t, err)
	equal(t, string(initial.Commit), pin)

	writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), strings.Replace(manifest, "instructions.md", "replacement.md", 1))
	writeFile(t, filepath.Join(repo, "roles/research/replacement.md"), "Use the new branch.\n")
	writeFile(t, filepath.Join(repo, "roles/research/instructions.md"), "Moved branch bytes.\n")
	branch := commitRoles(t, repo)
	writeFile(t, filepath.Join(repo, "roles/research/instructions.md"), "Dirty checkout bytes.\n")
	pinned, err := roles.Load(t.Context(), cfg, pin)
	check(t, err)
	equal(t, string(pinned.Commit), pin)
	role, err := pinned.For("research", "research")
	check(t, err)
	body := string(role.Instructions)
	first, second := strings.Index(body, "Read primary sources."), strings.Index(body, "Report exact units.")
	if first < 0 || second <= first || strings.Contains(body, "branch") || strings.Contains(body, "Dirty") {
		t.Fatalf("instruction bytes at pin = %q", body)
	}
	if !slices.Equal(role.Bridge.PermissionCeiling, []contract.Permission{"ro"}) ||
		role.Bridge.DefaultModel == nil || role.Bridge.DefaultModel.Model != "opus" ||
		!slices.Equal(role.Bridge.WorkTypes, []contract.Key{"research"}) {
		t.Fatalf("role bridge = %+v", role.Bridge)
	}
	if _, err := pinned.For("unconfigured", "research"); err == nil {
		t.Error("accepted manifest without a config bridge")
	}
	if _, err := pinned.For("unknown", "research"); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := pinned.For("research", "incompatible"); err == nil {
		t.Error("incompatible work type accepted")
	}
	moved, err := roles.Load(t.Context(), cfg, string(cfg.AgentSkills.Ref))
	check(t, err)
	equal(t, string(moved.Commit), branch)
	newRole, err := moved.For("research", "research")
	check(t, err)
	if !strings.Contains(string(newRole.Instructions), "Use the new branch.") {
		t.Errorf("moved ref instructions = %q", newRole.Instructions)
	}
	role.Instructions[0] ^= 1
	role.Bridge.PermissionCeiling[0] = "web"
	role.Bridge.WorkTypes[0] = "other"
	role.Bridge.DefaultModel.Model = "changed"
	oldRole, err := pinned.For("research", "research")
	check(t, err)
	equal(t, string(oldRole.Instructions), body)
	if !slices.Equal(oldRole.Bridge.PermissionCeiling, []contract.Permission{"ro"}) ||
		!slices.Equal(oldRole.Bridge.WorkTypes, []contract.Key{"research"}) ||
		oldRole.Bridge.DefaultModel == nil || oldRole.Bridge.DefaultModel.Model != "opus" {
		t.Errorf("caller mutation changed the pinned bridge: %+v", oldRole.Bridge)
	}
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
	} {
		t.Run(v.name, func(t *testing.T) {
			writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), v.body)
			bad := commitRoles(t, repo)
			if _, err := roles.Load(t.Context(), cfg, bad); err == nil {
				t.Fatal("invalid manifest accepted at load")
			}
		})
	}
	cfg.Roles["missing"] = cfg.Roles["research"]
	if _, err := roles.Load(t.Context(), cfg, pin); err == nil {
		t.Error("configured role with missing manifest accepted")
	}
}

func TestRoleInstructionEntries(t *testing.T) {
	repo, pin := skillsRepo(t)
	cfg, err := load(t, toml(t, repo))
	check(t, err)
	_, err = roles.Load(t.Context(), cfg, pin)
	check(t, err)

	t.Run("null", func(t *testing.T) {
		body := replace(t, manifest, "  - instructions.md\n", "  - instructions.md\n  - null\n")
		writeFile(t, filepath.Join(repo, "roles/research/role.yaml"), body)
		pin := commitRoles(t, repo)
		if _, err := roles.Load(t.Context(), cfg, pin); err == nil {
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
		if _, err := roles.Load(t.Context(), cfg, pin); err == nil {
			t.Fatal("role load accepted an instruction symlink in the pinned tree")
		}
	})
}
