package step10b_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

type prodSkill struct {
	id     string
	source string
	target string
}

// prodResearchSkills mirrors the real agent-skills roles/research/role.yaml
// skill list and nested registry target.
var prodResearchSkills = []prodSkill{
	{"codebase-inspection", "cli/software-development/codebase-inspection", "software-development/codebase-inspection"},
}

// prodUnselectedRepoSkills are additional repo-sourced skills in the real
// agent-skills registry that roles/research does not select.
var prodUnselectedRepoSkills = []prodSkill{
	{"host-configuration-ownership", "shared/self-hosted/host-configuration-ownership", "self-hosted/host-configuration-ownership"},
	{"github", "cli/software-development/github", "software-development/github"},
	{"dima-second-brain", "shared/note-taking/dima-second-brain", "note-taking/dima-second-brain"},
	{"hyperframes", "vendor/hyperframes", "hyperframes"},
}

func kfix7Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func kfix7Write(t *testing.T, path string, body []byte) {
	t.Helper()
	kfix7Must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	kfix7Must(t, os.WriteFile(path, body, 0o600))
}

func kfix7Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "user.name=fixture",
		"-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false",
	}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func kfix7SkillBody(id, tag string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Skill %s\n---\nBody for %s (%s).\n", id, id, id, tag)
}

func buildProdSkillsRepo(t *testing.T) (repo, pin string, role roles.Role) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "agent-skills")
	kfix7Must(t, os.MkdirAll(repo, 0o700))
	kfix7Git(t, repo, "init", "-b", "main", "--object-format=sha1")

	var roleYAML strings.Builder
	roleYAML.WriteString("version: \"1\"\nid: research\nstatus: active\ndescription: \"Read-only research role for Faro research tasks: answers a scoped question about code, docs or systems inside the container, every claim cited, nothing installed or edited.\"\ninstructions:\n  - ../shared/charter.md\n  - instructions.md\nskills:\n")
	var regYAML strings.Builder
	regYAML.WriteString("version: \"1\"\nskills:\n")
	regYAML.WriteString("  airtable:\n    source: bundled:randy/productivity/airtable\n    target: productivity/airtable\n")
	regYAML.WriteString("  local-only:\n    source: abs:/opt/unselected\n    target: ops/local-only\n")
	for _, s := range prodResearchSkills {
		fmt.Fprintf(&roleYAML, "  - %s\n", s.id)
		fmt.Fprintf(&regYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		kfix7Write(t, filepath.Join(repo, s.source, "SKILL.md"), []byte(kfix7SkillBody(s.id, "pinned")))
		if s.id == "codebase-inspection" {
			kfix7Write(t, filepath.Join(repo, s.source, "references", "issues.md"), []byte("Pinned codebase-inspection reference.\n"))
			kfix7Write(t, filepath.Join(repo, s.source, "scripts", "helper.sh"), []byte("#!/bin/sh\necho pinned\n"))
		}
	}
	for _, s := range prodUnselectedRepoSkills {
		fmt.Fprintf(&regYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		kfix7Write(t, filepath.Join(repo, s.source, "SKILL.md"), []byte(kfix7SkillBody(s.id, "pinned")))
	}
	kfix7Write(t, filepath.Join(repo, "roles", "shared", "charter.md"), []byte("Pinned shared charter.\n"))
	kfix7Write(t, filepath.Join(repo, "roles", "research", "instructions.md"), []byte("Pinned research instructions.\n"))
	kfix7Write(t, filepath.Join(repo, "roles", "research", "role.yaml"), []byte(roleYAML.String()))
	kfix7Write(t, filepath.Join(repo, "skills.yaml"), []byte(regYAML.String()))

	kfix7Git(t, repo, "add", ".")
	kfix7Git(t, repo, "commit", "-qm", "pinned skills")
	pin = kfix7Git(t, repo, "rev-parse", "HEAD")
	kfix7Git(t, repo, "branch", "selected", pin)

	// Advance HEAD and dirty the checkout to prove reads come only from pin.
	kfix7Write(t, filepath.Join(repo, "skills.yaml"), []byte("version: \"1\"\nskills: {}\n"))
	kfix7Git(t, repo, "commit", "-qam", "clear registry on main")
	kfix7Write(t, filepath.Join(repo, "cli", "software-development", "codebase-inspection", "SKILL.md"), []byte("Dirty checkout.\n"))

	cfg := contract.Config{
		Timeouts:    contract.ConfigTimeouts{GitS: 10},
		AgentSkills: contract.ConfigAgentSkills{Path: contract.AbsPath(repo), Ref: "selected"},
		Roles: map[string]contract.RoleBridge{
			"research": {
				PermissionCeiling: []contract.Permission{contract.PermissionRo},
				WorkTypes:         []contract.Key{"research"},
			},
		},
	}
	set, err := roles.Load(t.Context(), cfg, "selected")
	kfix7Must(t, err)
	if set.Commit != pin {
		t.Fatalf("loaded commit = %s, want %s", set.Commit, pin)
	}
	role, err = set.For("research", "research")
	kfix7Must(t, err)
	return repo, pin, role
}

// Install skills from a production-shaped agent-skills registry (nested targets,
// real research role skill list) using each skill id as the directory name under
// the per-run CLI config dir's skills/ subtree (ADR 0029).
// INV-3
func TestKfix7InstallSkillsUsesSkillIDWithNestedTargets(t *testing.T) {
	repo, pin, role := buildProdSkillsRepo(t)
	dest := filepath.Join(t.TempDir(), "cli")
	kfix7Must(t, os.MkdirAll(dest, 0o700))

	if err := roles.InstallSkills(t.Context(), repo, pin, role, dest); err != nil {
		t.Fatalf("InstallSkills failed on production-shaped nested-target registry: %v", err)
	}
	skillsRoot := filepath.Join(dest, "skills")
	for _, s := range prodResearchSkills {
		got, err := os.ReadFile(filepath.Join(skillsRoot, s.id, "SKILL.md"))
		if err != nil {
			t.Fatalf("missing installed skill %s under skills/%s: %v", s.id, s.id, err)
		}
		if string(got) != kfix7SkillBody(s.id, "pinned") {
			t.Errorf("skill %s body = %q, want pinned body", s.id, string(got))
		}
	}
	if got, err := os.ReadFile(filepath.Join(skillsRoot, "codebase-inspection", "references", "issues.md")); err != nil || string(got) != "Pinned codebase-inspection reference.\n" {
		t.Errorf("nested reference = (%q, %v)", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(skillsRoot, "codebase-inspection", "scripts", "helper.sh")); err != nil || string(got) != "#!/bin/sh\necho pinned\n" {
		t.Errorf("nested script = (%q, %v)", string(got), err)
	}
	for _, forbidden := range []string{"self-hosted", "software-development", "airtable", "local-only", "host-configuration-ownership", "github", "dima-second-brain", "hyperframes"} {
		if _, err := os.Lstat(filepath.Join(skillsRoot, forbidden)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected entry under skills/%s: %v", forbidden, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dest, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("InstallSkills unexpectedly created .claude under CLI config dir: %v", err)
	}

	t.Run("multiple-nested-target-skills", func(t *testing.T) {
		multiDest := filepath.Join(t.TempDir(), "cli")
		kfix7Must(t, os.MkdirAll(multiDest, 0o700))
		multi := roles.Role{Skills: []string{"codebase-inspection", "host-configuration-ownership", "github"}}
		if err := roles.InstallSkills(t.Context(), repo, pin, multi, multiDest); err != nil {
			t.Fatalf("InstallSkills failed on multiple nested-target skills: %v", err)
		}
		for _, id := range multi.Skills {
			got, err := os.ReadFile(filepath.Join(multiDest, "skills", id, "SKILL.md"))
			if err != nil || string(got) != kfix7SkillBody(id, "pinned") {
				t.Errorf("multi-skill %s = (%q, %v)", id, string(got), err)
			}
		}
		for _, forbidden := range []string{"self-hosted", "software-development"} {
			if _, err := os.Lstat(filepath.Join(multiDest, "skills", forbidden)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("multi-skill created nested target dir %s: %v", forbidden, err)
			}
		}
	})

	t.Run("rejects-invalid-skill-id", func(t *testing.T) {
		for _, bad := range []string{"../escape", "nested/id", "..", ""} {
			badDest := filepath.Join(t.TempDir(), "ws")
			kfix7Must(t, os.MkdirAll(badDest, 0o700))
			if err := roles.InstallSkills(t.Context(), repo, pin, roles.Role{Skills: []string{bad}}, badDest); err == nil {
				t.Errorf("accepted invalid skill id %q", bad)
			}
		}
	})

	t.Run("rejects-selected-bundled-skill", func(t *testing.T) {
		badDest := filepath.Join(t.TempDir(), "ws")
		kfix7Must(t, os.MkdirAll(badDest, 0o700))
		if err := roles.InstallSkills(t.Context(), repo, pin, roles.Role{Skills: []string{"airtable"}}, badDest); err == nil {
			t.Error("accepted selected bundled skill")
		}
	})
}

func buildFlatSkillRepo(t *testing.T) (repo, pin string, role roles.Role) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "agent-skills-flat")
	kfix7Must(t, os.MkdirAll(repo, 0o700))
	kfix7Git(t, repo, "init", "-b", "main", "--object-format=sha1")
	kfix7Write(t, filepath.Join(repo, "roles", "research", "role.yaml"), []byte("version: \"1\"\nid: research\nstatus: active\ndescription: \"Flat skill fixture.\"\ninstructions:\n  - instructions.md\nskills:\n  - flat-skill\n"))
	kfix7Write(t, filepath.Join(repo, "roles", "research", "instructions.md"), []byte("Pinned flat role instructions.\n"))
	kfix7Write(t, filepath.Join(repo, "skills.yaml"), []byte("version: \"1\"\nskills:\n  flat-skill:\n    source: repo:vendor/flat-skill\n    target: flat-skill\n"))
	kfix7Write(t, filepath.Join(repo, "vendor", "flat-skill", "SKILL.md"), []byte(kfix7SkillBody("flat-skill", "pinned")))
	kfix7Write(t, filepath.Join(repo, "vendor", "flat-skill", "references", "details.md"), []byte("Pinned nested detail.\n"))
	kfix7Git(t, repo, "add", ".")
	kfix7Git(t, repo, "commit", "-qm", "flat skill")
	pin = kfix7Git(t, repo, "rev-parse", "HEAD")

	cfg := contract.Config{
		Timeouts:    contract.ConfigTimeouts{GitS: 10},
		AgentSkills: contract.ConfigAgentSkills{Path: contract.AbsPath(repo), Ref: contract.Key(pin)},
		Roles: map[string]contract.RoleBridge{
			"research": {
				PermissionCeiling: []contract.Permission{contract.PermissionRo},
				WorkTypes:         []contract.Key{"research"},
			},
		},
	}
	set, err := roles.Load(t.Context(), cfg, pin)
	kfix7Must(t, err)
	role, err = set.For("research", "research")
	kfix7Must(t, err)
	return repo, pin, role
}

// Confine skill installation to the owned CLI config directory and refuse
// destination symlinks and collisions under skills/ (ADR 0029).
// INV-3
func TestKfix7InstallSkillsConfinesWorkspace(t *testing.T) {
	// Use a flat-target skill so destination symlink and collision checks are
	// exercised directly, independent of nested-target handling.
	repo, pin, oneSkill := buildFlatSkillRepo(t)

	type setupFn func(t *testing.T, cliDir, outside string) (check func(t *testing.T))
	cases := []struct {
		name  string
		setup setupFn
	}{
		{
			name: "skills-dir-symlink",
			setup: func(t *testing.T, cliDir, outside string) func(t *testing.T) {
				kfix7Must(t, os.Symlink(outside, filepath.Join(cliDir, "skills")))
				return func(t *testing.T) { assertDirEmpty(t, outside) }
			},
		},
		{
			name: "skills-dir-internal-symlink",
			setup: func(t *testing.T, cliDir, _ string) func(t *testing.T) {
				other := filepath.Join(cliDir, "other")
				kfix7Must(t, os.MkdirAll(other, 0o700))
				kfix7Must(t, os.Symlink("other", filepath.Join(cliDir, "skills")))
				return func(t *testing.T) { assertDirEmpty(t, other) }
			},
		},
		{
			name: "skill-dir-symlink",
			setup: func(t *testing.T, cliDir, outside string) func(t *testing.T) {
				kfix7Must(t, os.MkdirAll(filepath.Join(cliDir, "skills"), 0o700))
				kfix7Must(t, os.Symlink(outside, filepath.Join(cliDir, "skills", "flat-skill")))
				return func(t *testing.T) { assertDirEmpty(t, outside) }
			},
		},
		{
			name: "nested-dir-symlink",
			setup: func(t *testing.T, cliDir, outside string) func(t *testing.T) {
				kfix7Must(t, os.MkdirAll(filepath.Join(cliDir, "skills", "flat-skill"), 0o700))
				kfix7Must(t, os.Symlink(outside, filepath.Join(cliDir, "skills", "flat-skill", "references")))
				return func(t *testing.T) { assertDirEmpty(t, outside) }
			},
		},
		{
			name: "target-file-symlink",
			setup: func(t *testing.T, cliDir, outside string) func(t *testing.T) {
				canary := filepath.Join(outside, "canary.txt")
				kfix7Write(t, canary, []byte("original outside canary\n"))
				kfix7Must(t, os.MkdirAll(filepath.Join(cliDir, "skills", "flat-skill"), 0o700))
				kfix7Must(t, os.Symlink(canary, filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md")))
				return func(t *testing.T) {
					got, err := os.ReadFile(canary)
					kfix7Must(t, err)
					if string(got) != "original outside canary\n" {
						t.Errorf("symlink target outside CLI dir was overwritten: %q", string(got))
					}
				}
			},
		},
		{
			name: "existing-skill-dir-collision",
			setup: func(t *testing.T, cliDir, _ string) func(t *testing.T) {
				existing := filepath.Join(cliDir, "skills", "flat-skill", "existing.txt")
				kfix7Write(t, existing, []byte("pre-existing\n"))
				return func(t *testing.T) {
					got, err := os.ReadFile(existing)
					kfix7Must(t, err)
					if string(got) != "pre-existing\n" {
						t.Errorf("existing file changed: %q", string(got))
					}
					if _, err := os.Lstat(filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("wrote into colliding skill directory: %v", err)
					}
				}
			},
		},
		{
			name: "existing-file-collision",
			setup: func(t *testing.T, cliDir, _ string) func(t *testing.T) {
				existing := filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md")
				kfix7Write(t, existing, []byte("pre-existing skill\n"))
				return func(t *testing.T) {
					got, err := os.ReadFile(existing)
					kfix7Must(t, err)
					if string(got) != "pre-existing skill\n" {
						t.Errorf("colliding file was overwritten: %q", string(got))
					}
				}
			},
		},
		{
			name: "skills-is-regular-file",
			setup: func(t *testing.T, cliDir, _ string) func(t *testing.T) {
				existing := filepath.Join(cliDir, "skills")
				kfix7Write(t, existing, []byte("not a dir\n"))
				return func(t *testing.T) {
					got, err := os.ReadFile(existing)
					kfix7Must(t, err)
					if string(got) != "not a dir\n" {
						t.Errorf("skills file was altered: %q", string(got))
					}
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cliDir := filepath.Join(root, "cli")
			outside := filepath.Join(root, "outside")
			kfix7Must(t, os.MkdirAll(cliDir, 0o700))
			kfix7Must(t, os.MkdirAll(outside, 0o700))
			check := tc.setup(t, cliDir, outside)
			if err := roles.InstallSkills(t.Context(), repo, pin, oneSkill, cliDir); err == nil {
				t.Errorf("%s: InstallSkills succeeded, want refusal", tc.name)
			}
			check(t)
		})
	}

	t.Run("root-symlink", func(t *testing.T) {
		root := t.TempDir()
		outside := filepath.Join(root, "outside")
		kfix7Must(t, os.MkdirAll(outside, 0o700))
		cliLink := filepath.Join(root, "cli-link")
		kfix7Must(t, os.Symlink(outside, cliLink))
		if err := roles.InstallSkills(t.Context(), repo, pin, oneSkill, cliLink); err == nil {
			t.Error("InstallSkills followed symlinked destination root")
		}
		assertDirEmpty(t, outside)
	})

	t.Run("existing-noncolliding-cli-dir", func(t *testing.T) {
		cliDir := filepath.Join(t.TempDir(), "cli")
		settings := filepath.Join(cliDir, "settings.json")
		kfix7Write(t, settings, []byte("{}\n"))
		if err := roles.InstallSkills(t.Context(), repo, pin, oneSkill, cliDir); err != nil {
			t.Fatalf("InstallSkills refused non-colliding CLI dir: %v", err)
		}
		if got, err := os.ReadFile(settings); err != nil || string(got) != "{}\n" {
			t.Errorf("existing settings.json changed: (%q, %v)", string(got), err)
		}
	})
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	kfix7Must(t, err)
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("directory %s was written to: %v", dir, names)
	}
}

// End-to-end Prepare over IndependentCheckout + roles.InstallSkills into the
// per-run CLI dir refuses symlinks or collisions under <run dir>/cli/skills
// without writing anything outside the owned run directory (ADR 0029).
// INV-3
func TestKfix7PrepareRefusesCheckoutSkillSymlink(t *testing.T) {
	skillsRepo, pin, role := buildFlatSkillRepo(t)
	cases := []struct {
		name  string
		stage func(t *testing.T, cliDir, outsideDir, canary string)
	}{
		{
			name: "skills-dir-symlink-in-cli-dir",
			stage: func(t *testing.T, cliDir, outsideDir, _ string) {
				kfix7Must(t, os.MkdirAll(cliDir, 0o700))
				kfix7Must(t, os.Symlink(outsideDir, filepath.Join(cliDir, "skills")))
			},
		},
		{
			name: "skill-file-symlink-in-cli-dir",
			stage: func(t *testing.T, cliDir, _, canary string) {
				kfix7Must(t, os.MkdirAll(filepath.Join(cliDir, "skills", "flat-skill"), 0o700))
				kfix7Must(t, os.Symlink(canary, filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md")))
			},
		},
		{
			name: "skill-file-collision-in-cli-dir",
			stage: func(t *testing.T, cliDir, _, _ string) {
				kfix7Write(t, filepath.Join(cliDir, "skills", "flat-skill", "SKILL.md"), []byte("existing collision\n"))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			outsideDir := filepath.Join(root, "outside")
			kfix7Must(t, os.MkdirAll(outsideDir, 0o700))
			canary := filepath.Join(root, "canary.txt")
			kfix7Write(t, canary, []byte("untouched canary\n"))

			taskRepo := filepath.Join(root, "repo")
			remote := filepath.Join(root, "remote.git")
			kfix7Must(t, os.MkdirAll(taskRepo, 0o700))
			kfix7Git(t, taskRepo, "init", "-b", "main", "--object-format=sha1")
			kfix7Write(t, filepath.Join(taskRepo, "README.md"), []byte("fixture\n"))
			kfix7Git(t, taskRepo, "add", ".")
			kfix7Git(t, taskRepo, "commit", "-qm", "fixture checkout")
			kfix7Git(t, taskRepo, "clone", "--bare", "--no-hardlinks", ".", remote)
			kfix7Git(t, taskRepo, "remote", "add", "origin", remote)

			cmd := loadStartCommand(t, root, taskRepo, pin)
			var payload contract.CommandPayloadStartJob
			rawPayload, err := json.Marshal(cmd.Payload)
			kfix7Must(t, err)
			kfix7Must(t, json.Unmarshal(rawPayload, &payload))
			job := payload.Job

			cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
			tc.stage(t, cliDir, outsideDir, canary)

			state := newKfix7WorkerState(job)
			w := worker.New(worker.Dependencies{
				State:    state,
				Systemd:  absentSystemd{},
				Launcher: noopLauncher{},
				Checkout: prepare.IndependentCheckout(livewait.Bound(t)),
				Instructions: func(ctx context.Context, j contract.Job) (string, error) {
					if err := roles.InstallSkills(ctx, skillsRepo, pin, role, filepath.Join(string(j.Paths.RunDir), "cli")); err != nil {
						return "", err
					}
					return string(role.Instructions), nil
				},
				GitTimeout:      livewait.Bound(t),
				GitFetchTimeout: livewait.Bound(t),
				Now:             func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
				Revision:        contract.GitSHA(strings.Repeat("a", 40)),
				Executable:      "/nonexistent/faro",
			})

			if err := w.Handle(livewait.Context(t), cmd, 1); err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}
			if _, err := os.Stat(filepath.Join(string(job.Paths.RunDir), "job.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Prepare published job.json despite adversarial checkout: %v", err)
			}
			assertDirEmpty(t, outsideDir)
			if got, err := os.ReadFile(canary); err != nil || string(got) != "untouched canary\n" {
				t.Errorf("outside canary was modified: (%q, %v)", string(got), err)
			}
			ended := state.endedPayload(t)
			if ended.State != contract.TerminalStageRunStateFailed || ended.Failure == nil || ended.Failure.Class != contract.FailureClassSpawnError {
				t.Errorf("expected spawn_error failure from Prepare, got state=%s failure=%+v", ended.State, ended.Failure)
			}
		})
	}
}

func loadStartCommand(t *testing.T, root, taskRepo, pin string) contract.CommandRecord {
	t.Helper()
	cmd := shipped.Instance[contract.CommandRecord](t, "command.start-job")
	var payload contract.CommandPayloadStartJob
	pb, err := json.Marshal(cmd.Payload)
	kfix7Must(t, err)
	kfix7Must(t, json.Unmarshal(pb, &payload))
	job := payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(root, "runs", "0193a1b2c3d47e5f8a9b000000000002"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(root, "ws", "0193a1b2c3d47e5f8a9b000000000002"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(root, "tmp"))
	job.Repos = []contract.JobReposElem{{
		RepoID:     "faro",
		Kind:       contract.RepoKindPrimary,
		ClonePath:  contract.AbsPath(taskRepo),
		MainBranch: "main",
	}}
	job.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(root, "account.token"))
	job.Spec.Agent.AgentSkillsCommit = contract.GitSHA(pin)
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "runs"), 0o700))
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "ws"), 0o700))
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "tmp"), 0o700))
	kfix7Write(t, string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix7-fixture-token\n"))

	payload.Job = job
	var m map[string]any
	pb, err = json.Marshal(payload)
	kfix7Must(t, err)
	kfix7Must(t, json.Unmarshal(pb, &m))
	cmd.Payload = m
	return cmd
}

type kfix7WorkerState struct {
	mu     sync.Mutex
	job    contract.Job
	record contract.StageRunRecord
	run    broker.Run
	ended  *contract.EventPayloadStageRunEnded
}

func newKfix7WorkerState(job contract.Job) *kfix7WorkerState {
	capHeld := broker.Observation{Status: contract.BrokerStatusHeld}
	return &kfix7WorkerState{
		job: job,
		record: contract.StageRunRecord{
			ID:      job.StageRunID,
			TaskID:  job.TaskID,
			Stage:   job.Stage,
			Kind:    job.Kind,
			Attempt: job.Attempt,
			State:   contract.StageRunStateStarting,
		},
		run: broker.Run{
			Job:      &job,
			State:    contract.StageRunStateStarting,
			Capacity: &capHeld,
		},
	}
}

func (s *kfix7WorkerState) BrokerRun(context.Context, contract.UUID) (broker.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run, nil
}

func (s *kfix7WorkerState) StageRun(context.Context, contract.UUID) (contract.StageRunRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record, nil
}

func (s *kfix7WorkerState) Submit(_ context.Context, report contract.EventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(report)
	return nil
}

func (s *kfix7WorkerState) SubmitCompletion(_ context.Context, started, ended contract.EventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(started)
	s.apply(ended)
	return nil
}

func (s *kfix7WorkerState) apply(report contract.EventRecord) {
	if report.Kind == contract.EventKindStageRunStarted {
		ts := report.Ts
		s.record.StartedAt = &ts
		s.record.State = contract.StageRunStateRunning
		s.run.State = contract.StageRunStateRunning
		return
	}
	if report.Kind != contract.EventKindStageRunEnded {
		return
	}
	raw, err := json.Marshal(report.Payload)
	if err != nil {
		return
	}
	var end contract.EventPayloadStageRunEnded
	if err := json.Unmarshal(raw, &end); err != nil {
		return
	}
	s.ended = &end
	switch end.State {
	case contract.TerminalStageRunStateSucceeded:
		s.record.State = contract.StageRunStateSucceeded
	case contract.TerminalStageRunStateStopped:
		s.record.State = contract.StageRunStateStopped
	case contract.TerminalStageRunStateFailed:
		s.record.State = contract.StageRunStateFailed
	}
	s.run.State = s.record.State
}

func (s *kfix7WorkerState) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (s *kfix7WorkerState) OpenGateOn(context.Context, contract.UUID) (bool, error) { return true, nil }
func (s *kfix7WorkerState) RaiseAlert(context.Context, contract.AlertKind, string) error {
	return nil
}
func (s *kfix7WorkerState) ClearAlert(context.Context, contract.AlertKind, string) error {
	return nil
}

func (s *kfix7WorkerState) endedPayload(t *testing.T) contract.EventPayloadStageRunEnded {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended == nil {
		t.Fatal("worker never submitted stage_run.ended")
	}
	return *s.ended
}

type absentSystemd struct{}

func (absentSystemd) StartTransientUnit(context.Context, worker.UnitSpec) error { return nil }
func (absentSystemd) ListJobs(context.Context) ([]worker.UnitJob, error)        { return nil, nil }
func (absentSystemd) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{State: worker.UnitAbsent}, nil
}
func (absentSystemd) CancelJob(context.Context, int) error   { return nil }
func (absentSystemd) StopUnit(context.Context, string) error { return nil }

type noopLauncher struct{}

func (noopLauncher) Launch(_ context.Context, _ broker.Run, payload []string) (broker.Launch, error) {
	return broker.Launch{Argv: payload}, nil
}
