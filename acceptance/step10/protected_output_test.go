package step10_test

// The tests' output stays the tests': an rw-main run whose job carries a protected output may not change any path
// that output changed, matched as the whole path; and a read-only review run reads the output it is given, with the
// diff base its prompt names.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// earlierRun is the run whose output a job continues from or protects: a stand-in for write_tests or implement.
const earlierRun = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000e5")

// earlierOutput records, in Faro's clone of repo only, a commit on top of main writing files and deleting removed,
// under earlierRun's out ref as a harvest leaves it. It returns the main commit it started from and the output commit.
func earlierOutput(t *testing.T, repo contract.ConfigReposElem, files map[string]string, removed ...string) (base, commit string) {
	t.Helper()
	clone := string(repo.Path)
	base = git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "switch", "-q", "-c", "earlier-run")
	for _, name := range removed {
		must(t, os.Remove(filepath.Join(clone, filepath.FromSlash(name))))
	}
	commitFiles(t, clone, files, "earlier output")
	commit = git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "update-ref", outRefOf(earlierRun), commit)
	git(t, clone, "switch", "-q", "main")
	git(t, clone, "branch", "-q", "-D", "earlier-run")
	return base, commit
}

// protectingJob makes the start job continue from commit and protect earlierRun's output from base to commit, as
// core builds an implement job after write_tests.
func protectingJob(base, commit string) func(job map[string]any) {
	return func(job map[string]any) {
		repos := job["repos"].([]any)
		repos[0].(map[string]any)["checkout"] = map[string]any{"commit": commit, "from_run": string(earlierRun)}
		dev := job["dev"].(map[string]any)
		dev["protected_outputs"] = []any{map[string]any{"stage": "write_tests", "from_run": string(earlierRun),
			"base": base, "commit": commit}}
	}
}

// Prepare publishes every path the protected output changed, and the harvest refuses a change to one of them as
// permission_violation, whether an edit or a deletion; a same-named file elsewhere, or a root file named like a
// nested protected one, is ordinary work. The prompt names the protected paths.
func TestRwRunRefusesAChangeToAProtectedOutput(t *testing.T) {
	tests := map[string]string{"pkg/foo_test.go": "package pkg\n", "bar_test.go": "package main\n"}
	wantExact := []contract.RelPath{"bar_test.go", "pkg/foo_test.go"}
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, ws string)
		// refused is the protected path the run changes; "" for a run that changes none.
		refused string
	}{
		{"an edited test", func(t *testing.T, ws string) {
			writeTree(t, ws, map[string]string{"pkg/foo_test.go": "package pkg // weakened\n", "src/main.go": "package main // x\n"})
		}, "pkg/foo_test.go"},
		{"a deleted test", func(t *testing.T, ws string) {
			must(t, os.Remove(filepath.Join(ws, "bar_test.go")))
			addNote(t, ws)
		}, "bar_test.go"},
		{"namesakes elsewhere", func(t *testing.T, ws string) {
			writeTree(t, ws, map[string]string{"sub/bar_test.go": "package sub\n", "foo_test.go": "package main\n",
				"src/main.go": "package main\n\nfunc main() {}\n"})
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAdapter(t, func(t *testing.T) {
				gitPath := lookGit(t)
				repo := devFixtureRepo(t)
				base, commit := earlierOutput(t, repo, tests)
				f := preparedRun(t)
				withGit(t, f, gitPath)
				out := runDev(t, f, devRun{repo: repo, memMiB: 4096, startJob: protectingJob(base, commit), edit: tc.edit})
				job := out.published
				if job == nil || job.Dev == nil {
					t.Fatal("no published rw-main job with its dev block")
				}
				if !slices.Equal(job.Dev.ProtectedExact, wantExact) {
					t.Fatalf("published protected paths %q, want %q, the protected output's diff", job.Dev.ProtectedExact, wantExact)
				}
				promptNames(t, *job, wantExact...)
				checkIndependentCheckout(t, string(job.Paths.Workspace), commit)
				runs := out.detail.StageRuns
				if tc.refused == "" {
					succeededOnce(t, out.detail)
					if runs[0].Output == nil {
						t.Fatal("the run recorded no output")
					}
					equal(t, "changed paths", changedPaths(t, repo.Path, commit, string(runs[0].Output.Commit)),
						"foo_test.go\nsrc/main.go\nsub/bar_test.go")
					return
				}
				if len(runs) != 1 || runs[0].State != contract.StageRunStateFailed ||
					optional(runs[0].FailureClass) != string(contract.FailureClassPermissionViolation) || runs[0].Output != nil {
					t.Fatalf("runs %q, want one failed(permission_violation) with no output", ended(runs))
				}
				if len(out.detail.Gates) != 1 || out.detail.Gates[0].Kind != contract.GateKindFailure {
					t.Fatalf("gates %+v, want one failure gate", out.detail.Gates)
				}
				if got := refIn(t, repo.Path, outRefOf(job.StageRunID)); got != "" {
					t.Errorf("a refused harvest left its out ref at %s", got)
				}
			})
		})
	}
}

// reviewDeclaration is the dev probe's one stage made a read-only review: ro on ro-main with the agent image.
func reviewDeclaration(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(devDeclaration(t), &d))
	a := d["stages"].([]any)[0].(map[string]any)["agent"].(map[string]any)
	a["permissions"], a["image"] = []any{"ro"}, "agent"
	a["workspace"] = map[string]any{"zero": nil, "one": "ro-main", "many": nil}
	// A tree policy is an rw-main rule; the read-only stage keeps its outcomes' member rules only.
	if rules, ok := a["outcomes"].(map[string]any); ok {
		for _, r := range rules {
			for _, k := range []string{"tree_policy", "tree_policy_after", "protected_edit"} {
				delete(r.(map[string]any), k)
			}
		}
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// A read-only run whose job carries a checkout reads that commit, held only by an out ref of Faro's clone, in an
// independent clone mounted read-only, and its prompt names the commit, the run it came from and the diff base. The
// agent image has no git, and a deleted file is not in the checkout, so the prompt carries the change itself: the
// patch from the diff base to the commit, a deleted file's removed lines included.
func TestReviewRunReadsTheJobCheckoutReadOnly(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devFixtureRepo(t)
		base, commit := earlierOutput(t, repo, map[string]string{"src/main.go": "package main\n\nfunc main() {}\n"},
			"docs/guide.md")
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{declaration: reviewDeclaration(t), repo: repo, memMiB: 4096,
			edit: func(*testing.T, string) {},
			startJob: func(job map[string]any) {
				repos := job["repos"].([]any)
				repos[0].(map[string]any)["checkout"] = map[string]any{"commit": commit, "from_run": string(earlierRun),
					"diff_base": base}
			}})
		succeededOnce(t, out.detail)
		job := out.published
		equal(t, "workspace kind", job.WorkspaceKind, contract.WorkspaceKindRoMain)
		ws := string(job.Paths.Workspace)
		checkIndependentCheckout(t, ws, commit)
		if ro, ok := bindMounts(created(t, f))[ws]; !ok || !ro {
			t.Errorf("checkout mount %v (read-only %v), want it read-only", ok, ro)
		}
		promptNames(t, *job, contract.RelPath(commit), contract.RelPath(earlierRun), contract.RelPath(base))
		prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
		for _, line := range []string{"--- a/docs/guide.md", "-guide", "+++ b/src/main.go", "+func main() {}"} {
			if !strings.Contains(prompt, "\n"+line+"\n") {
				t.Errorf("review prompt lacks the patch line %q from %s to %s", line, base, commit)
			}
		}
	})
}

// A stage that writes the repo's protected paths, as a test author writes the acceptance suite, gets a job whose
// published protected list is empty, so its change to such a path is recorded; the same change from an ordinary
// rw-main run is refused. What it wrote is then protected from the implement run by its output, not by the contract.
func TestTestAuthorRunMayChangeTheRepoProtectedPaths(t *testing.T) {
	for _, writes := range []bool{true, false} {
		name := "ordinary run"
		if writes {
			name = "writes protected paths"
		}
		t.Run(name, func(t *testing.T) {
			withAdapter(t, func(t *testing.T) {
				gitPath := lookGit(t)
				repo := devFixtureRepo(t)
				f := preparedRun(t)
				withGit(t, f, gitPath)
				out := runDev(t, f, devRun{repo: repo, memMiB: 4096,
					startJob: func(job map[string]any) {
						if writes {
							job["dev"].(map[string]any)["writes_protected_paths"] = true
						}
					},
					edit: func(t *testing.T, ws string) {
						writeTree(t, ws, map[string]string{"docs/guide.md": "guide, with a new case\n", "docs/new_test.md": "case\n"})
					}})
				job := out.published
				if job == nil || job.Dev == nil {
					t.Fatal("no published rw-main job with its dev block")
				}
				runs := out.detail.StageRuns
				if !writes {
					if len(runs) != 1 || optional(runs[0].FailureClass) != string(contract.FailureClassPermissionViolation) {
						t.Fatalf("runs %q, want one failed(permission_violation): docs/ is protected", ended(runs))
					}
					return
				}
				if len(job.Dev.Protected) != 0 {
					t.Fatalf("published protected paths %q, want none for a stage that writes them", job.Dev.Protected)
				}
				succeededOnce(t, out.detail)
				if runs[0].Output == nil {
					t.Fatal("the run recorded no output")
				}
				equal(t, "changed paths", changedPaths(t, repo.Path, string(runs[0].Output.Base), string(runs[0].Output.Commit)),
					"docs/guide.md\ndocs/new_test.md")
			})
		})
	}
}

// The writable prompt names the repository's check as data and leaves its expected outcome to the stage's own
// guidance: a test author expects the check to fail, an implementer to pass. No line naming the check argv states an
// outcome.
func TestRwPromptNamesTheCheckWithoutItsOutcome(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096})
		job := out.published
		if job == nil || job.Dev == nil {
			t.Fatal("no published rw-main job with its dev block")
		}
		argv, err := json.Marshal(job.Dev.CheckArgv)
		must(t, err)
		prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
		named := false
		for _, line := range strings.Split(prompt, "\n") {
			if !strings.Contains(line, string(argv)) {
				continue
			}
			named = true
			lower := strings.ToLower(line)
			for _, word := range []string{"pass", "succeed", "green", "fail", "until"} {
				if strings.Contains(lower, word) {
					t.Errorf("the prompt's check line %q states an outcome (%q); the stage guidance owns it", line, word)
				}
			}
		}
		if !named {
			t.Errorf("the prompt names no check argv %s", argv)
		}
	})
}
