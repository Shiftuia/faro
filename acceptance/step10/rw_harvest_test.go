package step10_test

// The harvest end to end (E4, harvest-to-out-ref): the payload records an rw-main run's tree as one commit on its
// out ref once its container is closed, the end report carries the output, and the out ref goes with a failed end
// but survives a worker restart while its run lives.
//
// `rw_harvest_test.go` (E4, `harvest-to-out-ref`) runs the payload's harvest: before the payload, the test writes the
// agent's work into the checkout (by default `notes/change.txt`, so a `done` result has a change). It assumes
// `worker.Dependencies.SecretScanner` (the gitleaks adapter's `New` over the host's gitleaks, found as in
// `acceptance/harvest`), config `[harvest]` and `[git] author` copied into `job.Dev.Harvest`, and the run's out ref
// `refs/faro/out/<32 hex>` in the repo's clone. A restart is a second `worker.New` over the same dependencies with the
// clone listed, calling `Startup` while the run is live.
//
// Its review round adds: the agent commits in, or moves the `HEAD` of, the workspace's `.git` (the base stays the
// checkout commit); a done run that changes nothing but Prepare's `.faro-owner` fails `harvest_refused`; the fake
// Podman's `unconfirmed-close` file makes every `inspect`, `exists`, `rm`, `stop` and `kill` after the first turn fail
// as a timeout would (`devRun.execMayFail` keeps the payload's error). The fixture's `[harvest]` carries the limits
// config load would default, as core copies them without defaulting again.
//
// Its fix pass adds: `devRun.result` replaces members of the agent's result body (a `blocked` result with a null
// question); `devRun.state` stands between the worker and the writer (`disagreeingState` turns a succeeded end's
// status from `done` to `blocked`, so the writer records `failed(invalid_output)`). The unconfirmed-close test lifts
// the fault once the payload has returned, so collection can end the run.

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

var faroAuthor = contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"}

// gitleaksPath is the host's scanner: FARO_TEST_GITLEAKS, else gitleaks on the PATH go test started with, else
// ~/bin/gitleaks. A scan is never skipped, so without one the test fails.
func gitleaksPath(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("FARO_TEST_GITLEAKS"); path != "" {
		return path
	}
	if path, err := lookHost("gitleaks"); err == nil {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if info, err := os.Stat(filepath.Join(home, "bin", "gitleaks")); err == nil && info.Mode()&0o111 != 0 {
			return filepath.Join(home, "bin", "gitleaks")
		}
	}
	t.Fatal("no gitleaks: put it on PATH or in ~/bin, or set FARO_TEST_GITLEAKS")
	return ""
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

// addNote is the default agent work: one new file outside every protected path.
func addNote(t *testing.T, ws string) {
	writeTree(t, ws, map[string]string{"notes/change.txt": "the agent's work\n"})
}

func outRefOf(run contract.UUID) string {
	return "refs/faro/out/" + strings.ReplaceAll(string(run), "-", "")
}

// refIn is the object name refname points at in clone, or "".
func refIn(t *testing.T, clone contract.AbsPath, refname string) string {
	t.Helper()
	return git(t, string(clone), "for-each-ref", "--format=%(objectname)", refname)
}

func devFixtureRepo(t *testing.T) contract.ConfigReposElem {
	t.Helper()
	return devRepo(t, map[string]string{
		"faro-contract.toml":       devContract(devTable("build", `["docs/"]`, "1024")),
		".github/workflows/ci.yml": "on: push\n",
		"docs/guide.md":            "guide\n",
		"src/main.go":              "package main\n",
	}, nil)
}

// A sensitive change is the agent's work like any other: the run succeeds, and its commit names the path for the
// owner who merges it.
func TestRwRunRecordsItsTreeAsOneCommit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, edit: func(t *testing.T, ws string) {
			writeTree(t, ws, map[string]string{"src/main.go": "package main\n\nfunc main() {}\n", "notes/change.txt": "new\n",
				".github/workflows/ci.yml": "on: [push, pull_request]\n"})
		}})
		succeededOnce(t, out.detail)
		job, run := out.published, out.detail.StageRuns[0]
		if run.Output == nil {
			t.Fatal("the succeeded rw-main run recorded no output")
		}
		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		ref := outRefOf(job.StageRunID)
		want := contract.StageOutput{RepoID: repo.ID, Base: contract.GitSHA(base), Commit: run.Output.Commit, Ref: ref}
		if !reflect.DeepEqual(*run.Output, want) {
			t.Fatalf("output %+v, want %+v", *run.Output, want)
		}
		commit := string(run.Output.Commit)
		equal(t, "out ref", refIn(t, repo.Path, ref), commit)
		equal(t, "parent", git(t, string(repo.Path), "log", "-1", "--format=%P", commit), base)
		stamp := strconv.FormatInt(fixtureClock().Unix(), 10)
		equal(t, "identity and dates", git(t, string(repo.Path), "log", "-1", "--format=%an <%ae> %at %cn <%ce> %ct", commit),
			"Faro Harvest <faro@example.invalid> "+stamp+" Faro Harvest <faro@example.invalid> "+stamp)
		message := "Fixture change\n\nChanged the fixture.\n\nFaro-Task: " + string(out.detail.Task.ID) +
			"\nFaro-Run: " + string(job.StageRunID) + "\nFaro-Code: " + string(job.Spec.Agent.Route.CLI) + "/" +
			string(job.Spec.Agent.Route.Model) + "\nFaro-Sensitive: .github/workflows/ci.yml"
		equal(t, "message", git(t, string(repo.Path), "log", "-1", "--format=%B", commit), message)
		equal(t, "src/main.go", git(t, string(repo.Path), "show", commit+":src/main.go"), "package main\n\nfunc main() {}")
		equal(t, "notes/change.txt", git(t, string(repo.Path), "show", commit+":notes/change.txt"), "new")
		equal(t, "commits", git(t, string(repo.Path), "rev-list", "--count", base+".."+commit), "1")
		// Prepare's owner marker at the workspace root is Faro's, never the agent's work.
		equal(t, "changed paths", changedPaths(t, repo.Path, base, commit), ".github/workflows/ci.yml\nnotes/change.txt\nsrc/main.go")
	})
}

// changedPaths is every path commit changes against base, one per line, sorted.
func changedPaths(t *testing.T, clone contract.AbsPath, base, commit string) string {
	t.Helper()
	return git(t, string(clone), "diff-tree", "--no-commit-id", "--name-only", "-r", base, commit)
}

// objectCount is the clone's object count, loose and packed.
func objectCount(t *testing.T, clone contract.AbsPath) int {
	t.Helper()
	total := 0
	for _, line := range strings.Split(git(t, string(clone), "count-objects", "-v"), "\n") {
		key, value, _ := strings.Cut(line, ": ")
		if key == "count" || key == "in-pack" {
			n, err := strconv.Atoi(value)
			must(t, err)
			total += n
		}
	}
	return total
}

// The agent owns the workspace's .git: a commit it made there, then its HEAD moved to another commit Faro's clone
// holds, never changes the base. The harvest starts from the commit Prepare checked out.
func TestRwHarvestStartsFromTheCheckoutCommit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devRepo(t, map[string]string{
			"faro-contract.toml": devContract(devTable("build", `["docs/"]`, "1024")),
			"src/main.go":        "package main\n",
		}, map[string]string{"feature.txt": "a commit the clone holds\n"})
		feature := git(t, string(repo.Path), "rev-parse", "refs/remotes/origin/feature")
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, edit: func(t *testing.T, ws string) {
			addNote(t, ws)
			git(t, ws, "add", "notes/change.txt")
			git(t, ws, "commit", "-qm", "the agent's own commit")
			must(t, os.WriteFile(filepath.Join(ws, ".git", "HEAD"), []byte(feature+"\n"), 0o600))
		}})
		succeededOnce(t, out.detail)
		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		if b := out.published.Dev.Base; b == nil || string(*b) != base {
			t.Errorf("published base %v, want the checkout commit %s", b, base)
		}
		o := out.detail.StageRuns[0].Output
		if o == nil || string(o.Base) != base {
			t.Fatalf("output %+v, want its base the checkout commit %s", o, base)
		}
		commit := string(o.Commit)
		equal(t, "parent", git(t, string(repo.Path), "log", "-1", "--format=%P", commit), base)
		equal(t, "changed paths", changedPaths(t, repo.Path, base, commit), "notes/change.txt")
	})
}

// A container whose end nothing confirms may still hold a process writing to the checkout: its tree is never
// harvested, and the run never succeeds. Once the payload has given up, Podman answers again (the timeout is over),
// so collection, which never settles a run before its container's close is confirmed, can end it.
func TestRwRunIsNotHarvestedUntilItsContainerIsGone(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		var before, afterPayload int
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, execMayFail: true,
			beforeExec: func(t *testing.T, _ contract.Job, _ worker.Dependencies) {
				before = objectCount(t, repo.Path)
				f.fake.put(t, "unconfirmed-close", "")
			},
			afterExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
				afterPayload = objectCount(t, repo.Path)
				if got := refIn(t, repo.Path, outRefOf(job.StageRunID)); got != "" {
					t.Errorf("the payload recorded an unconfirmed container's tree at %s", got)
				}
				for _, fault := range []string{"unconfirmed-close", "turned"} {
					must(t, os.Remove(filepath.Join(f.fake.root, fault)))
				}
			},
		})
		if out.execErr == nil {
			t.Error("the payload reported no error for a container it could not confirm gone")
		}
		if afterPayload != before {
			t.Errorf("the payload left %d objects in the clone, %d before it", afterPayload, before)
		}
		for _, r := range out.detail.StageRuns {
			if r.State == contract.StageRunStateSucceeded || r.Output != nil {
				t.Errorf("run %s(%s) with output %v, want no success and no output", r.State, optional(r.FailureClass), r.Output)
			}
		}
		if got := refIn(t, repo.Path, outRefOf(out.published.StageRunID)); got != "" {
			t.Errorf("an unconfirmed container's tree was recorded at %s", got)
		}
		if after := objectCount(t, repo.Path); after != before {
			t.Errorf("the clone holds %d objects, %d before the payload", after, before)
		}
	})
}

// A payload that wrote its out ref and then failed (here a nested repository, which the harvest refuses as a gitlink,
// after a ref a lost payload would have left) has no output: its ref goes once the failed end is committed.
func TestRwOutRefGoesWithAFailedEnd(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096,
			edit: func(t *testing.T, ws string) {
				sub := filepath.Join(ws, "vendor", "sub")
				writeTree(t, sub, map[string]string{"lib.go": "package lib\n"})
				git(t, sub, "init", "-q")
				git(t, sub, "add", "-A")
				git(t, sub, "commit", "-qm", "nested")
			},
			beforeExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
				git(t, string(repo.Path), "update-ref", outRefOf(job.StageRunID), git(t, string(repo.Path), "rev-parse", "HEAD"))
			},
		})
		wantRefusedThenRetried(t, out.detail, contract.FailureClassHarvestRefused)
		if got := refIn(t, repo.Path, outRefOf(out.published.StageRunID)); got != "" {
			t.Errorf("the failed run's out ref is still at %s", got)
		}
	})
}

// The writer, not the worker's own report, decides how a run ended. A payload harvested a done result, but the
// writer records the end failed (here it sees the result's status disagree with its route, as it would if the
// worker's checks drifted from its own): that run has no output, and its out ref goes once the end is committed.
func TestRwOutRefGoesWhenTheWriterRecordsTheRunFailed(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		harvested := false
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096,
			state: func(s worker.State) worker.State { return disagreeingState{s} },
			afterExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
				harvested = harvested || refIn(t, repo.Path, outRefOf(job.StageRunID)) != ""
			},
		})
		if !harvested {
			t.Fatal("the payload recorded no out ref: nothing here tests its removal")
		}
		runs := out.detail.StageRuns
		if len(runs) == 0 || runs[0].State != contract.StageRunStateFailed ||
			optional(runs[0].FailureClass) != string(contract.FailureClassInvalidOutput) {
			t.Fatalf("runs %q, want the first failed(invalid_output)", ended(runs))
		}
		equal(t, "out refs", outRefs(t, repo.Path), "")
	})
}

// disagreeingState is the writer, except that a succeeded end reaches it with its result's status changed from
// its route's done to blocked.
type disagreeingState struct{ worker.State }

func (s disagreeingState) Submit(ctx context.Context, report contract.EventRecord) error {
	return s.State.Submit(ctx, disagree(report))
}

func (s disagreeingState) SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error {
	return s.State.SubmitCompletion(ctx, started, disagree(ended))
}

func disagree(report contract.EventRecord) contract.EventRecord {
	if report.Kind != contract.EventKindStageRunEnded || report.Payload["state"] != "succeeded" {
		return report
	}
	if result, ok := report.Payload["result"].(map[string]any); ok {
		if body, ok := result["body"].(map[string]any); ok {
			body["status"] = "blocked"
		}
	}
	return report
}

// outRefs is every ref under refs/faro/out/ in clone, one per line.
func outRefs(t *testing.T, clone contract.AbsPath) string {
	t.Helper()
	return git(t, string(clone), "for-each-ref", "--format=%(refname)", "refs/faro/out/")
}

// A worker that starts up while a run it did not see end is still live sweeps no out ref: the run's payload already
// recorded it, and the run then ends succeeded with that output.
func TestRwOutRefOfALiveRunSurvivesARestart(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		var recorded string
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096,
			afterExec: func(t *testing.T, job contract.Job, deps worker.Dependencies) {
				recorded = refIn(t, repo.Path, outRefOf(job.StageRunID))
				if recorded == "" {
					t.Fatal("the payload recorded no out ref")
				}
				deps.Clones = []contract.AbsPath{repo.Path}
				must(t, worker.New(deps).Startup(withTimeout(t)))
				if got := refIn(t, repo.Path, outRefOf(job.StageRunID)); got != recorded {
					t.Errorf("after the restart the live run's out ref is %q, want %s", got, recorded)
				}
			},
		})
		succeededOnce(t, out.detail)
		if o := out.detail.StageRuns[0].Output; o == nil || string(o.Commit) != recorded {
			t.Errorf("output %+v, want the commit %s the payload recorded", o, recorded)
		}
		equal(t, "out ref", refIn(t, repo.Path, outRefOf(out.published.StageRunID)), recorded)
	})
}

func TestRwPrepareBelowTheFreeSpaceFloorClonesNothing(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		warnings := captureWarnings(t)
		// 16 TiB: more than any test host's workspace_root has free.
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096, minFreeMiB: 16777216})
		runs := out.detail.StageRuns
		if len(runs) == 0 || runs[0].State != contract.StageRunStateFailed || optional(runs[0].FailureClass) != string(contract.FailureClassSpawnError) {
			t.Fatalf("runs %q, want the first failed(spawn_error)", ended(runs))
		}
		for _, r := range runs {
			if r.State == contract.StageRunStateSucceeded {
				t.Errorf("a run below the free-space floor succeeded: %q", ended(runs))
			}
		}
		warnedAbout(t, warnings, "min_free_mib")
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("a run below the free-space floor reached a container command")
		}
		err := filepath.WalkDir(out.workspaceRoot, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.Name() == ".git" {
				t.Errorf("Prepare cloned below the free-space floor: %s", path)
			}
			return nil
		})
		must(t, err)
	})
}
