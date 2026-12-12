package roles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// skillsRegistry is a skills.yaml shaped like the live agent-skills one: repo skills whose targets nest one or two
// segments, a bundled one and an absolute one, none of which InstallSkills may install under its target.
const skillsRegistry = `version: "1"
skills:
  codebase-inspection:
    source: repo:cli/software-development/codebase-inspection
    target: software-development/codebase-inspection
  host-configuration-ownership:
    source: repo:shared/self-hosted/host-configuration-ownership
    target: self-hosted/host-configuration-ownership
  github:
    source: repo:cli/software-development/github
    target: software-development/github
  flat-skill:
    source: repo:vendor/flat-skill
    target: flat-skill
  airtable:
    source: bundled:randy/productivity/airtable
    target: productivity/airtable
  local-only:
    source: abs:/opt/unselected
    target: ops/local-only
`

func skillBody(id string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Skill %s\n---\nPinned body for %s.\n", id, id, id)
}

// pinnedSkillsRepo commits skillsRegistry and its repo skills' trees, then moves HEAD past that commit and dirties the
// checkout, so only a read at the returned pin finds the pinned bytes.
func pinnedSkillsRepo(t *testing.T) (repo, pin string) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "agent-skills")
	files := map[string]string{
		"skills.yaml": skillsRegistry,
		"cli/software-development/codebase-inspection/SKILL.md":             skillBody("codebase-inspection"),
		"cli/software-development/codebase-inspection/references/issues.md": "Pinned reference.\n",
		"cli/software-development/codebase-inspection/scripts/helper.sh":    "#!/bin/sh\necho pinned\n",
		"shared/self-hosted/host-configuration-ownership/SKILL.md":          skillBody("host-configuration-ownership"),
		"cli/software-development/github/SKILL.md":                          skillBody("github"),
		"vendor/flat-skill/SKILL.md":                                        skillBody("flat-skill"),
		"vendor/flat-skill/references/details.md":                           "Pinned detail.\n",
	}
	for name, body := range files {
		writeSkillFixture(t, filepath.Join(repo, name), body)
	}
	skillsGit(t, repo, "init", "-q", "-b", "main", "--object-format=sha1")
	skillsGit(t, repo, "add", ".")
	skillsGit(t, repo, "commit", "-qm", "pinned skills")
	pin = skillsGit(t, repo, "rev-parse", "HEAD")
	writeSkillFixture(t, filepath.Join(repo, "skills.yaml"), "version: \"1\"\nskills: {}\n")
	skillsGit(t, repo, "commit", "-qam", "clear the registry on main")
	writeSkillFixture(t, filepath.Join(repo, "vendor/flat-skill/SKILL.md"), "Dirty checkout.\n")
	return repo, pin
}

func skillsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture",
		"-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeSkillFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantSkillFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = (%q, %v), want %q", path, got, err, want)
	}
}

func wantNoEntry(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists (%v), want nothing there", path, err)
	}
}

func wantEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("%s was written to: %s", dir, e.Name())
	}
}

// A selected skill lands under skills/<skill id> with its whole pinned tree, however many segments its registry
// target nests, and nothing lands under a target, an unselected skill or the CLI dir's .claude (ADR 0029). An id that
// is no single path segment, and a bundled skill, are refused.
func TestInstallSkillsUsesSkillIDUnderNestedTargets(t *testing.T) {
	repo, pin := pinnedSkillsRepo(t)
	dest := t.TempDir()
	selected := []string{"codebase-inspection", "host-configuration-ownership", "github"}
	if err := InstallSkills(t.Context(), repo, pin, Role{Skills: selected}, dest); err != nil {
		t.Fatalf("InstallSkills of nested-target skills: %v", err)
	}
	skills := filepath.Join(dest, "skills")
	for _, id := range selected {
		wantSkillFile(t, filepath.Join(skills, id, "SKILL.md"), skillBody(id))
	}
	wantSkillFile(t, filepath.Join(skills, "codebase-inspection", "references", "issues.md"), "Pinned reference.\n")
	wantSkillFile(t, filepath.Join(skills, "codebase-inspection", "scripts", "helper.sh"), "#!/bin/sh\necho pinned\n")
	for _, absent := range []string{"software-development", "self-hosted", "productivity", "airtable", "local-only", "flat-skill"} {
		wantNoEntry(t, filepath.Join(skills, absent))
	}
	wantNoEntry(t, filepath.Join(dest, ".claude"))

	for _, bad := range []string{"../escape", "nested/id", "..", "", "airtable"} {
		if err := InstallSkills(t.Context(), repo, pin, Role{Skills: []string{bad}}, t.TempDir()); err == nil {
			t.Errorf("InstallSkills accepted skill %q", bad)
		}
	}
}

// Nothing under the CLI dir's skills/ is followed or overwritten: a symlink at skills, at the skill's own directory,
// at a directory or file inside it, or an entry already holding a selected skill's place refuses the install, and
// nothing outside the CLI dir, nor the entry in the way, is written (ADR 0029, INV-3).
func TestInstallSkillsRefusesSymlinksAndCollisionsUnderTheCLIDir(t *testing.T) {
	repo, pin := pinnedSkillsRepo(t)
	role := Role{Skills: []string{"flat-skill"}}
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
	}
	// Each setup stages cli and returns the check of what the refusal must have left alone.
	for name, setup := range map[string]func(t *testing.T, cli, outside string) func(t *testing.T){
		"skills a symlink out": func(t *testing.T, cli, outside string) func(*testing.T) {
			link(t, outside, filepath.Join(cli, "skills"))
			return func(t *testing.T) { wantEmptyDir(t, outside) }
		},
		"skills a symlink within": func(t *testing.T, cli, _ string) func(*testing.T) {
			other := filepath.Join(cli, "other")
			link(t, "other", filepath.Join(cli, "skills"))
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatal(err)
			}
			return func(t *testing.T) { wantEmptyDir(t, other) }
		},
		"skill dir a symlink": func(t *testing.T, cli, outside string) func(*testing.T) {
			link(t, outside, filepath.Join(cli, "skills", "flat-skill"))
			return func(t *testing.T) { wantEmptyDir(t, outside) }
		},
		"nested dir a symlink": func(t *testing.T, cli, outside string) func(*testing.T) {
			link(t, outside, filepath.Join(cli, "skills", "flat-skill", "references"))
			return func(t *testing.T) { wantEmptyDir(t, outside) }
		},
		"skill file a symlink": func(t *testing.T, cli, outside string) func(*testing.T) {
			canary := filepath.Join(outside, "canary.txt")
			writeSkillFixture(t, canary, "outside canary\n")
			link(t, canary, filepath.Join(cli, "skills", "flat-skill", "SKILL.md"))
			return func(t *testing.T) { wantSkillFile(t, canary, "outside canary\n") }
		},
		"skill dir already there": func(t *testing.T, cli, _ string) func(*testing.T) {
			existing := filepath.Join(cli, "skills", "flat-skill", "existing.txt")
			writeSkillFixture(t, existing, "pre-existing\n")
			return func(t *testing.T) {
				wantSkillFile(t, existing, "pre-existing\n")
				wantNoEntry(t, filepath.Join(cli, "skills", "flat-skill", "SKILL.md"))
			}
		},
		"skill file already there": func(t *testing.T, cli, _ string) func(*testing.T) {
			existing := filepath.Join(cli, "skills", "flat-skill", "SKILL.md")
			writeSkillFixture(t, existing, "pre-existing\n")
			return func(t *testing.T) { wantSkillFile(t, existing, "pre-existing\n") }
		},
		"skills a regular file": func(t *testing.T, cli, _ string) func(*testing.T) {
			writeSkillFixture(t, filepath.Join(cli, "skills"), "not a dir\n")
			return func(t *testing.T) { wantSkillFile(t, filepath.Join(cli, "skills"), "not a dir\n") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			cli, outside := filepath.Join(root, "cli"), filepath.Join(root, "outside")
			for _, dir := range []string{cli, outside} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			check := setup(t, cli, outside)
			if err := InstallSkills(t.Context(), repo, pin, role, cli); err == nil {
				t.Error("InstallSkills succeeded, want a refusal")
			}
			check(t)
		})
	}
}

// The CLI dir itself must be a real directory: a symlink to one is refused however many trailing slashes name it,
// since os.Lstat follows a link through a trailing slash, while a real one, holding other files or named with a
// trailing slash, takes the install and keeps what it held.
func TestInstallSkillsRefusesASymlinkedCLIDirWhateverItsTrailingSlashes(t *testing.T) {
	repo, pin := pinnedSkillsRepo(t)
	role := Role{Skills: []string{"flat-skill"}}
	for _, suffix := range []string{"", "/", "//"} {
		root := t.TempDir()
		outside := filepath.Join(root, "outside")
		if err := os.Mkdir(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "cli")); err != nil {
			t.Fatal(err)
		}
		if err := InstallSkills(t.Context(), repo, pin, role, filepath.Join(root, "cli")+suffix); err == nil {
			t.Errorf("InstallSkills followed the symlinked CLI dir named with %q", suffix)
		}
		wantEmptyDir(t, outside)
	}

	cli := filepath.Join(t.TempDir(), "cli")
	writeSkillFixture(t, filepath.Join(cli, "settings.json"), "{}\n")
	if err := InstallSkills(t.Context(), repo, pin, role, cli+"/"); err != nil {
		t.Fatalf("InstallSkills refused a real CLI dir named with a trailing slash: %v", err)
	}
	wantSkillFile(t, filepath.Join(cli, "skills", "flat-skill", "SKILL.md"), skillBody("flat-skill"))
	wantSkillFile(t, filepath.Join(cli, "skills", "flat-skill", "references", "details.md"), "Pinned detail.\n")
	wantSkillFile(t, filepath.Join(cli, "settings.json"), "{}\n")
}
