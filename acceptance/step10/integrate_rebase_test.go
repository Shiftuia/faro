package step10_test

// A conflict return starts rebased (explicit-rebase-base): the implement run whose input is an integrate conflict no
// longer rebases by hand. Core gives its job dev.rebase, onto the conflict's main from the task's diff base; Prepare puts
// the task's change on that main with git's three-way merge as one start commit, conflicted files holding markers,
// held by refs/faro/start/<run hex>, and publishes dev.base (the conflict's main) and dev.start (that commit). The
// harvest checks protected paths against the start and records on the base, so a protected test edit after the return
// is the declared test return, and a conflict in a protected path ends rebase_conflict before any container. GC
// removes start refs with their run. The fixture is integrate_test.go's; landingOutcome also hands back the writer,
// its database and its config.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/maintenance"
)

// startRefOf is the start ref Prepare holds a rebased run's start commit by.
func startRefOf(run contract.UUID) string {
	return "refs/faro/start/" + strings.ReplaceAll(string(run), "-", "")
}

// returnedFrom reports a job whose typed input is an integrate run's result: the implement run a return created.
func returnedFrom(job contract.Job) bool {
	return job.Stage == "implement" && job.Spec.Agent != nil && job.Spec.Agent.Inputs.StageResult != nil &&
		job.Spec.Agent.Inputs.StageResult.Stage == "integrate"
}

// conflictMarkers is the text of a conflicted file from its first marker line to the end of its last, and what
// precedes and follows it; ok is false unless the file holds exactly one conflict.
func conflictMarkers(content string) (before, conflict, after string, ok bool) {
	for _, marker := range []string{"<<<<<<<", "=======", ">>>>>>>"} {
		if strings.Count(content, marker) != 1 {
			return "", "", "", false
		}
	}
	open, closing := strings.Index(content, "<<<<<<<"), strings.Index(content, ">>>>>>>")
	end := closing + strings.Index(content[closing:], "\n") + 1
	if end <= closing {
		end = len(content)
	}
	return content[:open], content[open:end], content[end:], true
}

// wantStartedOnMain requires the published job of the returned implement run to carry dev.rebase onto main from
// from, dev.base main and dev.start start, a commit whose only parent is main in Faro's clone.
func wantStartedOnMain(t *testing.T, repo contract.ConfigReposElem, job contract.Job, main, from, start string) {
	t.Helper()
	dev := job.Dev
	if dev == nil || dev.Rebase == nil || string(dev.Rebase.Onto) != main || string(dev.Rebase.From) != from {
		t.Fatalf("returned implement job dev %+v, want dev.rebase onto the conflict's main %s from the diff base %s", dev, main, from)
	}
	if dev.Base == nil || string(*dev.Base) != main {
		t.Errorf("published dev.base %v, want the conflict's main %s", dev.Base, main)
	}
	if dev.Start == nil || string(*dev.Start) != start || start == main {
		t.Errorf("published dev.start %v, want the start commit the workspace held, %s", dev.Start, start)
	}
	equal(t, "the start commit's parents", parentsOf(t, string(repo.Path), start), main)
}

// After implement's base was fixed, main took a commit editing the line the task edits. The implement run the conflict
// returns to starts at the start commit, on that main: the task's note as its change made it, the program with
// conflict markers holding both lines, its job naming the rebase, the main as dev.base and the start as dev.start,
// and the start ref holding it while the run runs. The run takes main's line; its output is recorded on main's commit
// and the next integrate lands the note alone there. No earlier job rebases.
func TestAConflictReturnStartsOnMainWithTheChangeApplied(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0, live, clone := liveMain(t, repo), string(*repo.LivePath), string(repo.Path)
		var m1, head, program, notes, held string
		resolve := func(t *testing.T, ws string) {
			head = git(t, ws, "rev-parse", "HEAD")
			program = string(read(t, filepath.Join(ws, "src", "main.go")))
			notes = string(read(t, filepath.Join(ws, "notes", "change.txt")))
			writeTree(t, ws, map[string]string{"src/main.go": mainsLine})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
			{stage: "implement", edit: resolve},
		}}},
			beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1),
			beforeRun: func(t *testing.T, job contract.Job) {
				if returnedFrom(job) {
					held = refIn(t, repo.Path, startRefOf(job.StageRunID))
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		equal(t, "conflict main", string(integrateOutcome(t, runs[3], contract.IntegrateStatusConflict).Main), m1)
		wantReturnedInput(t, out, runs[4], runs[3])
		if first := out.jobs[runs[0].ID].Dev; first == nil || first.Rebase != nil || first.Start != nil {
			t.Fatalf("the first implement job's dev %+v, want neither dev.rebase nor dev.start", first)
		}
		wantStartedOnMain(t, repo, out.jobs[runs[4].ID], m1, m0, head)
		equal(t, "the start ref while the run runs", held, head)
		equal(t, "the task's note in the start", notes, "the agent's work\n")
		if _, conflict, _, ok := conflictMarkers(program); !ok || !strings.Contains(conflict, "// main's line") ||
			!strings.Contains(conflict, "// the task's line") {
			t.Fatalf("the start's program %q, want one conflict holding main's line and the task's", program)
		}

		rebased := runs[4]
		if rebased.State != contract.StageRunStateSucceeded || rebased.Output == nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v, want succeeded with an output",
				rebased.State, optional(rebased.FailureClass), rebased.Output)
		}
		equal(t, "the output's base", string(rebased.Output.Base), m1)
		equal(t, "the output's parents", parentsOf(t, clone, string(rebased.Output.Commit)), m1)
		equal(t, "the output's change", git(t, clone, "diff", "--name-only", m1, string(rebased.Output.Commit)), "notes/change.txt")
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt")
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
	})
}

// linesFile is a nine-line file on main before the task: the task edits its second and eighth lines, main its second.
const linesFile = "src/lines.txt"

func lines(second, eighth string) string {
	return "one\n" + second + "\nthree\nfour\nfive\nsix\nseven\n" + eighth + "\nnine\n"
}

// The task edits two lines of a file far apart, main one of them: the start holds the task's other line as the change
// made it and conflict markers around the shared line alone, every other line as main has it. The run resolves the
// shared line and the next integrate lands its resolution with the task's other line on main's commit.
func TestAConflictReturnMarksOnlyTheConflictedLines(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		laptopPush(t, repo, map[string]string{linesFile: lines("two", "eight")}, "nine lines")
		git(t, string(*repo.LivePath), "pull", "-q", "--ff-only", "origin", "main")
		live := string(*repo.LivePath)
		tasksEighth, resolvedSecond := "eight, as the task has it", "two, as main and the task agree"
		var m1, before, conflict, after string
		var marked bool
		resolve := func(t *testing.T, ws string) {
			before, conflict, after, marked = conflictMarkers(string(read(t, filepath.Join(ws, filepath.FromSlash(linesFile)))))
			writeTree(t, ws, map[string]string{linesFile: lines(resolvedSecond, tasksEighth)})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit two lines", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{linesFile: lines("two, as the task has it", tasksEighth)})},
			{stage: "implement", edit: resolve},
		}}},
			beforeIntegrate: func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
				if n == 0 {
					m1 = laptopPush(t, repo, map[string]string{linesFile: lines("two, as main has it", "eight")}, "main edits line two")
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		if !marked {
			t.Fatalf("the start's %s holds no single conflict", linesFile)
		}
		equal(t, "the lines before the conflict", before, "one\n")
		equal(t, "the lines after the conflict", after, "three\nfour\nfive\nsix\nseven\n"+tasksEighth+"\nnine\n")
		for _, side := range []string{"two, as main has it\n", "two, as the task has it\n"} {
			if !strings.Contains(conflict, side) {
				t.Errorf("the conflict %q lacks %q", conflict, side)
			}
		}
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), linesFile)
		equal(t, "landed lines", git(t, live, "show", commit+":"+linesFile)+"\n", lines(resolvedSecond, tasksEighth))
	})
}

// testsFile is a test on main before the task, which the task's test author edits.
const testsFile = "tests/flow_test.go"

func flowTest(second string) string {
	return "package tests\n\n// line one\n" + second + "\n// line three\n"
}

// testedFixture is landingFixture whose main, pushed and pulled into the live_path before any task, holds testsFile.
func testedFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	f, repo := landingFixture(t, integrating())
	laptopPush(t, repo, map[string]string{testsFile: flowTest("// line two")}, "a test")
	git(t, string(*repo.LivePath), "pull", "-q", "--ff-only", "origin", "main")
	return f, repo
}

// testAuthorEdits is write_tests' run editing testsFile's second line.
func testAuthorEdits() agentStep {
	return agentStep{stage: "write_tests", edit: editFiles(map[string]string{testsFile: flowTest("// line two, as the test author has it")}),
		result: map[string]any{"test_right": nil, "no_tests": nil}}
}

// implemented is a done implement result's members beside a done result's.
var implemented = map[string]any{"test_wrong": nil, "rerun": nil}

// Main and the task's test author edited the same line of a protected test: the integrate conflict returns the task
// to implement, whose Prepare cannot put the change on main without a conflict in that path. The run ends
// rebase_conflict before any container, with no output, out ref or start ref, and a failure gate on it at once; main,
// the live_path and the task's earlier outputs stay as they were.
func TestAConflictInAProtectedPathFailsBeforeAnyContainer(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := testedFixture(t)
		m0 := liveMain(t, repo)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: authoredDeclaration(t), testAuthor: true,
			tasks: []landingTask{{title: "Edit the test's subject", steps: []agentStep{
				testAuthorEdits(),
				{stage: "implement", edit: editFiles(map[string]string{"notes/change.txt": "the agent's work\n"}), result: implemented},
			}}},
			beforeIntegrate: func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
				if n == 0 {
					m1 = laptopPush(t, repo, map[string]string{testsFile: flowTest("// line two, as main has it")}, "main edits the test")
				}
			}})
		d := out.details[0]
		runs := wantStages(t, d, "write_tests", "implement", "check", "deliver", "integrate", "implement")
		conflict := integrateOutcome(t, runs[4], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		failed := runs[5]
		if failed.State != contract.StageRunStateFailed || optional(failed.FailureClass) != string(contract.FailureClassRebaseConflict) ||
			failed.Output != nil || failed.Result != nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v and result %v, want failed(rebase_conflict) and neither",
				failed.State, optional(failed.FailureClass), failed.Output, failed.Result)
		}
		if create, execs := checkContainer(t, f, failed.ID); create != nil || len(execs) != 0 {
			t.Errorf("the run created container %q with %d commands, want none", create, len(execs))
		}
		equal(t, "the run's out ref", refIn(t, repo.Path, outRefOf(failed.ID)), "")
		equal(t, "start refs", refIn(t, repo.Path, "refs/faro/start/"), "")
		g := openFailureGate(d)
		if g == nil || g.StageRunID == nil || *g.StageRunID != failed.ID {
			t.Fatalf("open gate %+v, want a failure gate on the returned implement run at once", g)
		}
		equal(t, "task state", d.Task.State, contract.TaskStateBlocked)
		for _, r := range runs[:2] {
			if r.Output == nil {
				t.Fatalf("%s run %s recorded no output", r.Stage, r.ID)
			}
			wantRecordedOutput(t, repo, r, r.Output.Commit)
		}
		equal(t, "the remote's main", mainHead(t, repo), m1)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}

// After the conflict return the implement run takes main's line in the program and also corrects the test author's
// protected test. It ends test_wrong, not permission_violation: its evidence carries the test's diff, its output is the
// resolution recorded on main's commit with the test as its author wrote it. The author answers test_right, implement's
// unchanged done is an empty commit on that output, and the task lands on main's commit with the note and the test.
func TestAProtectedTestEditAfterAConflictReturnIsTheTestReturn(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live, clone := string(*repo.LivePath), string(repo.Path)
		test, corrected := "tests/guide_test.go", "package tests // corrected by the implementer\n"
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: authoredDeclaration(t), testAuthor: true,
			tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
				{stage: "write_tests", edit: editFiles(map[string]string{test: "package tests\n"}),
					result: map[string]any{"test_right": nil, "no_tests": nil}},
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"}),
					result: implemented},
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": mainsLine, test: corrected}), result: implemented},
				{stage: "write_tests", edit: unchanged, result: map[string]any{"status": "test_right",
					"test_right": map[string]any{"reason": "The test pins the brief."}, "no_tests": nil}},
				{stage: "implement", edit: unchanged, result: implemented},
			}}},
			beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1)})
		runs := wantStages(t, out.details[0], "write_tests", "implement", "check", "deliver", "integrate",
			"implement", "write_tests", "implement", "check", "deliver", "integrate")
		equal(t, "conflict main", string(integrateOutcome(t, runs[4], contract.IntegrateStatusConflict).Main), m1)
		ret := runs[5]
		if ret.State != contract.StageRunStateSucceeded || ret.RoutingKey == nil || *ret.RoutingKey != "test_wrong" || ret.Output == nil {
			t.Fatalf("the returned implement run ended %s(%s) routed %v with output %v, want succeeded on test_wrong with an output",
				ret.State, optional(ret.FailureClass), ret.RoutingKey, ret.Output)
		}
		raw, err := json.Marshal(*ret.Result)
		must(t, err)
		for _, want := range []string{test, "corrected by the implementer"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("the return %s lacks %q: its evidence is the protected test's diff", raw, want)
			}
		}
		equal(t, "the return's output base", string(ret.Output.Base), m1)
		equal(t, "the return's output parents", parentsOf(t, clone, string(ret.Output.Commit)), m1)
		equal(t, "the return's program", git(t, clone, "show", string(ret.Output.Commit)+":src/main.go"), strings.TrimSpace(mainsLine))
		equal(t, "the return's test", git(t, clone, "show", string(ret.Output.Commit)+":"+test), "package tests")

		commit := wantLanded(t, integrateOutcome(t, runs[10], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt\n"+test)
		equal(t, "landed test", git(t, live, "show", commit+":"+test), "package tests")
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
	})
}

// collectGarbage runs GC through the flow's database and config on a clock past the workspace retention.
func collectGarbage(t *testing.T, out landingOutcome) {
	t.Helper()
	later := fixtureClock().AddDate(0, 0, out.cfg.Maintenance.WorkspaceRetentionDays+1)
	result, err := maintenance.New(out.db, out.cfg, func() time.Time { return later }, nil).Run(t.Context(),
		contract.CommandPayloadRunMaintenance{Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator})
	must(t, err)
	if result.GC == nil {
		t.Fatal("gc returned no gc result")
	}
}

// A rebased run's start ref lives while its run does and goes at GC once its task closed, as its out ref does: after a
// returned run that succeeded and landed, and after one refused for its own protected edit, and its one retry (task
// 8796) refused the same way, whose task the owner cancelled.
func TestStartRefsGoWithTheirRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		own  map[string]string
	}{
		{"succeeded", nil},
		{"failed", map[string]string{"docs/agent.md": "the agent's own doc\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := landingFixture(t, integrating())
				var m1, held string
				resolution := map[string]string{"src/main.go": mainsLine}
				for name, content := range tc.own {
					resolution[name] = content
				}
				steps := []agentStep{
					{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
					{stage: "implement", edit: editFiles(resolution)},
				}
				if tc.own != nil {
					steps = append(steps, steps[1])
				}
				out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: steps}},
					beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1),
					beforeRun: func(t *testing.T, job contract.Job) {
						if returnedFrom(job) {
							held = refIn(t, repo.Path, startRefOf(job.StageRunID))
						}
					}})
				runs := out.details[0].StageRuns
				if len(runs) < 5 || !returnedFrom(out.jobs[runs[4].ID]) {
					t.Fatalf("runs %q, want a returned implement run fifth", ended(runs))
				}
				if held == "" {
					t.Fatal("no start ref held the returned run's start commit while it ran")
				}
				task := out.details[0].Task
				if tc.own != nil {
					equal(t, "the returned run's end", optional(runs[4].FailureClass), string(contract.FailureClassPermissionViolation))
					if len(runs) != 6 || !returnedFrom(out.jobs[runs[5].ID]) {
						t.Fatalf("runs %q, want the returned run's one retry sixth", ended(runs))
					}
					equal(t, "the retry's end", optional(runs[5].FailureClass), string(contract.FailureClassPermissionViolation))
					_, err := out.writer.CancelTask(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, task.ID,
						contract.CancelRequest{Schema: "faro.task-cancel.v1", IdempotencyKey: "cancel-refused-return", Reason: "owner gives up"})
					must(t, err)
				} else if o := task.Outcome; o == nil || o.Code != "landed" {
					t.Fatalf("outcome %+v, want landed", o)
				}
				collectGarbage(t, out)
				equal(t, "start refs after gc", refIn(t, repo.Path, "refs/faro/start/"), "")
				equal(t, "out refs after gc", refIn(t, repo.Path, "refs/faro/out/"), "")
			})
		})
	}
}
