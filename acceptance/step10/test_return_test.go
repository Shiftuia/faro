package step10_test

// The test return through the writer, the dispatcher, the container worker and its harvest on local Git: an
// implementer's test_wrong sends the task back to the test author on the implementer's recorded tree; the author's
// fixed tests or test_right run implement fresh, whose unchanged done is recorded as an empty commit on its checkout
// so the check takes the corrected tree. test_right must leave the tree unchanged. An implementer's done right after
// the tests, with or without a return, is an empty commit when unchanged (declared-stage-outcomes, task 5979).

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

const (
	testsSchemaFile = "schemas/result.tests.v3.json"
	implSchemaFile  = "schemas/result.implement.v4.json"
	// fixtureTest is the protected test the scripts write and dispute.
	fixtureTest = "tests/fixture_test.go"
)

// returnDeclaration is dev.repo v8 as released (whose implementer may not change the tests; v9 lets it) cut by
// cutDeclaration.
func returnDeclaration(t *testing.T) []byte {
	t.Helper()
	return cutDeclaration(t, shipped.Released(t, "dev.repo", 8))
}

// cutDeclaration is the dev.repo declaration raw cut to write_tests, implement and check, active and named devProbe:
// its writers' edges, the test return included, as declared, but implement's rerun, which goes to the check (no
// script ends rerun); a passed check ends checked, a failed one opens a failure gate; its terminal outcomes are the
// ends its edges and their exhausted targets reach, and failed when it ends on a failure class.
func cutDeclaration(t *testing.T, raw []byte) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(raw, &d))
	d["name"], d["status"] = devProbe, "active"
	delete(d, "gaps")
	d["stages"] = d["stages"].([]any)[:3]
	if id := d["stages"].([]any)[2].(map[string]any)["id"]; id != "check" {
		t.Fatalf("dev.repo's third stage is %v, want check", id)
	}
	d["stages"].([]any)[1].(map[string]any)["input_from"] = []any{"write_tests", "check", "implement"}
	to := func(gate, end any) map[string]any { return map[string]any{"stage": nil, "gate": gate, "end": end} }
	edges := []any{
		map[string]any{"from": "check", "on": "passed", "to": to(nil, "checked")},
		map[string]any{"from": "check", "on": "failed", "to": to("failure", nil)},
	}
	// Without integrate, rerun's precondition names no stage of the declaration.
	if rules, ok := d["stages"].([]any)[1].(map[string]any)["agent"].(map[string]any)["outcomes"].(map[string]any); ok {
		if rerun, ok := rules["rerun"].(map[string]any); ok {
			delete(rerun, "only_after")
		}
	}
	for _, e := range d["edges"].([]any) {
		m := e.(map[string]any)
		if m["from"] == "implement" && m["on"] == "rerun" {
			m["to"] = map[string]any{"stage": "check", "gate": nil, "end": nil}
		}
		if from := m["from"]; from == "write_tests" || from == "implement" {
			edges = append(edges, e)
		}
	}
	terminal := []any{"checked"}
	for _, e := range edges {
		if exhausted, ok := e.(map[string]any)["exhausted"].(map[string]any); ok && exhausted["end"] != nil &&
			!slices.Contains(terminal, exhausted["end"]) {
			terminal = append(terminal, exhausted["end"])
		}
	}
	if classes, _ := d["ends_on_failure"].([]any); len(classes) > 0 {
		terminal = append(terminal, "failed")
	}
	d["edges"], d["terminal_outcomes"] = edges, terminal
	out, err := json.Marshal(d)
	must(t, err)
	return out
}

// agentStep is one scripted agent run: the stage it must be, its work on the checkout and its result's members
// over a done result's.
type agentStep struct {
	stage  contract.Key
	edit   func(t *testing.T, ws string)
	result map[string]any
}

// returnFlow is one task of returnDeclaration through the writer, the dispatcher and the container worker on the
// fake Podman: each agent run takes the next step, a check exits 0, and an open decision gate is answered "ours".
type returnFlow struct {
	repo  contract.ConfigReposElem
	steps []agentStep
	// declaration, when set, replaces returnDeclaration (named devProbe); schemas, when set, are the result schemas
	// it names by schemas/<file>, instead of the shipped tests and implement schemas.
	declaration []byte
	schemas     map[string][]byte
}

type returnOutcome struct {
	detail contract.TaskDetail
	// jobs are the published jobs by run.
	jobs map[contract.UUID]contract.Job
	// workspaces holds, by run, the files the agent found before its edit.
	found map[contract.UUID]map[string]string
}

func editFiles(files map[string]string) func(t *testing.T, ws string) {
	return func(t *testing.T, ws string) { writeTree(t, ws, files) }
}

func unchanged(*testing.T, string) {}

// asked is a blocked result asking which repo is meant.
func asked() map[string]any {
	return map[string]any{"status": "blocked", "question": map[string]any{"text": "Which repo is meant?",
		"default_option": "ours", "options": []any{map[string]any{"id": "ours", "label": "Ours"},
			map[string]any{"id": "theirs", "label": "Theirs"}}}}
}

// testWrong is an implementer's test_wrong disputing the fixture test alone.
func testWrong() map[string]any {
	return testsWrong(1)
}

// testsWrong is an implementer's test_wrong disputing n tests of the fixture file, each with its reason, under one
// evidence block: each name is long, as a subtest path of a real suite is, so that the list together runs far past the
// 500 characters one test name may take.
func testsWrong(n int) map[string]any {
	tests := make([]any, 0, n)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("%s TestFixture/case_%02d_%s", fixtureTest, i, strings.Repeat("contradicts_ac_1_", 5))
		tests = append(tests, map[string]any{"test": name, "reason": fmt.Sprintf("Case %d wants 2; AC-1 says 1.", i)})
	}
	return map[string]any{"status": "test_wrong", "test_wrong": map[string]any{"tests": tests,
		"evidence": "fixture_test.go:1: want 2"}}
}

func testRight() map[string]any {
	return map[string]any{"status": "test_right", "test_right": map[string]any{"reason": "AC-1 says 2."}}
}

func runReturnFlow(t *testing.T, f runFixture, flow returnFlow) returnOutcome {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, flow.repo, 4096)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	cfg.Roles["test-author"] = cfg.Roles["dev"]
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, rev, fixtureClock, nil, local)

	raw := flow.declaration
	if raw == nil {
		raw = returnDeclaration(t)
	}
	files := map[string][]byte{devProbe + ".json": raw}
	if flow.schemas == nil {
		all := shipped.AllSchemas(t)
		flow.schemas = map[string][]byte{testsSchemaFile: all[testsSchemaFile], implSchemaFile: shipped.ResultSchemaFile(t, implSchemaFile)}
	}
	maps.Copy(files, flow.schemas)
	decls, err := worktype.Load(files)
	must(t, err)
	must(t, writer.ApplyConfig(ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.WorkType, spec.Role, spec.Options = devProbe, nil, nil
	spec.Repos = []contract.TaskRepo{{RepoID: flow.repo.ID, Kind: contract.RepoKindPrimary}}
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, spec, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))

	out := returnOutcome{jobs: map[contract.UUID]contract.Job{}, found: map[contract.UUID]map[string]string{}}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Revision: rev, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	steps := slices.Clone(flow.steps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		out.jobs[job.StageRunID] = job
		f.fake.put(t, "running", runName(job.StageRunID))
		if job.Kind != contract.StageKindCheck {
			if len(steps) == 0 {
				t.Fatalf("an unscripted %s run", job.Stage)
			}
			step := steps[0]
			steps = steps[1:]
			if job.Stage != step.stage {
				t.Fatalf("a %s run where the script has %s", job.Stage, step.stage)
			}
			result := nullMembers(t, job)
			for k, v := range step.result {
				result[k] = v
			}
			f.fake.put(t, "turn-false", string(devTurn(t, job, result)))
			f.fake.put(t, "turn-true", string(devTurn(t, job, result)))
			ws := string(job.Paths.Workspace)
			out.found[job.StageRunID] = treeFiles(t, ws)
			step.edit(t, ws)
		}
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	handled := map[contract.UUID]bool{}
	detail := func() contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
		must(t, err)
		if !found {
			t.Fatal("the task is missing")
		}
		return d
	}
	// Each round starts what is admitted; a quiet round answers the open decision gate, and nothing open ends it.
	for round, answers := 0, 0; round < 20; round++ {
		started := 0
		must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if cmd.Kind != contract.CommandKindStartJob || handled[cmd.ID] {
				return nil
			}
			handled[cmd.ID] = true
			started++
			if err := writer.ReconcileCapacity(ctx); err != nil {
				return err
			}
			return w.Handle(ctx, cmd, attempt)
		}))
		must(t, writer.Schedule(ctx))
		if started != 0 {
			continue
		}
		var open *contract.GateRecord
		for _, g := range detail().Gates {
			if g.State == contract.GateStateOpen && g.Kind == contract.GateKindDecision {
				open = &g
			}
		}
		if open == nil || answers == 3 {
			break
		}
		answers++
		reason := contract.ReasonText("ours")
		_, err := writer.AnswerGate(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, open.ID,
			contract.AnswerRequest{Schema: "faro.answer-request.v1", IdempotencyKey: contract.IdempotencyKey("answer-" + string(open.ID)),
				Option: "ours", Reason: &reason})
		must(t, err)
		must(t, writer.Schedule(ctx))
	}
	if len(steps) != 0 {
		t.Errorf("%d scripted steps never ran, the first at %s\nruns %q", len(steps), steps[0].stage, ended(detail().StageRuns))
	}
	out.detail = detail()
	return out
}

// nullMembers is a result's members beyond devTurn's own, each null: every top-level property of the job's result
// schema that names an outcome-bound payload (test_right, no_tests, test_wrong, rerun).
func nullMembers(t *testing.T, job contract.Job) map[string]any {
	t.Helper()
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	must(t, json.Unmarshal([]byte(job.Spec.Agent.Result.Schema), &schema))
	out := map[string]any{}
	for _, member := range []string{"test_right", "no_tests", "test_wrong", "rerun", "recheck"} {
		if _, ok := schema.Properties[member]; ok {
			out[member] = nil
		}
	}
	return out
}

// treeFiles is every regular file under ws but .git and Prepare's marker, by slash path, with its content.
func treeFiles(t *testing.T, ws string) map[string]string {
	t.Helper()
	files := map[string]string{}
	must(t, filepath.WalkDir(ws, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(ws, path)
		if err != nil {
			return err
		}
		if d.IsDir() && rel == ".git" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() && rel != ".faro-owner" {
			files[filepath.ToSlash(rel)] = string(read(t, path))
		}
		return nil
	}))
	return files
}

// runsOf is the task's runs in the order they were created, with each one's stage.
func runsOf(detail contract.TaskDetail) (runs []contract.StageRunRecord, stages []contract.Key) {
	runs = detail.StageRuns
	for _, r := range runs {
		stages = append(stages, r.Stage)
	}
	return runs, stages
}

// wantStages requires the task's runs, oldest first, at stages.
func wantStages(t *testing.T, detail contract.TaskDetail, stages ...contract.Key) []contract.StageRunRecord {
	t.Helper()
	runs, got := runsOf(detail)
	if !slices.Equal(got, stages) {
		t.Fatalf("runs at %v (%q), want %v", got, ended(runs), stages)
	}
	return runs
}

// wantReturn requires run's published job to carry the test return side from the run from.
func wantReturn(t *testing.T, out returnOutcome, run contract.UUID, side contract.TestReturnSide, from contract.UUID) {
	t.Helper()
	job, ok := out.jobs[run]
	if !ok || job.Dev == nil {
		t.Fatalf("no published job with a dev block for run %s", run)
	}
	got := job.Dev.TestReturn
	if side == "" {
		if got != nil {
			t.Fatalf("%s job carries test return %+v, want none", job.Stage, *got)
		}
		return
	}
	if got == nil || got.Side != side || got.FromRun != from {
		t.Fatalf("%s job test return %+v, want side %s from run %s", job.Stage, got, side, from)
	}
}

// wantEmptyCommit requires run's output to be one new commit on its checkout recording the checkout's tree, under
// the run's out ref, and returns it.
func wantEmptyCommit(t *testing.T, repo contract.ConfigReposElem, run contract.StageRunRecord, checkout contract.GitSHA) contract.GitSHA {
	t.Helper()
	if run.State != contract.StageRunStateSucceeded || run.Output == nil {
		t.Fatalf("%s %s(%s) with output %v, want a succeeded run that recorded an output", run.Stage, run.State,
			optional(run.FailureClass), run.Output)
	}
	o := run.Output
	clone := string(repo.Path)
	if o.Base != checkout || o.Commit == checkout {
		t.Fatalf("output %s on %s, want a new commit on the checkout %s", o.Commit, o.Base, checkout)
	}
	equal(t, "the empty commit's parent", git(t, clone, "rev-parse", string(o.Commit)+"^"), string(checkout))
	equal(t, "the empty commit's tree", git(t, clone, "rev-parse", string(o.Commit)+"^{tree}"),
		git(t, clone, "rev-parse", string(checkout)+"^{tree}"))
	equal(t, "the run's out ref", refIn(t, repo.Path, outRefOf(run.ID)), string(o.Commit))
	return o.Commit
}

// wantChecked requires the check run to have passed on commit, the one its published job checked out, and the task
// to have ended checked.
func wantChecked(t *testing.T, out returnOutcome, check contract.StageRunRecord, from contract.UUID, commit contract.GitSHA) {
	t.Helper()
	job := out.jobs[check.ID]
	if len(job.Repos) != 1 || job.Repos[0].Checkout == nil || job.Repos[0].Checkout.Commit != commit ||
		job.Repos[0].Checkout.FromRun != from {
		t.Fatalf("check job repos %+v, want the checkout %s from run %s", job.Repos, commit, from)
	}
	equal(t, "checked commit", checkVerdict(t, check, contract.CheckStatusPassed).Commit, commit)
	if o := out.detail.Task.Outcome; o == nil || o.Code != "checked" {
		t.Fatalf("outcome %+v, want checked", o)
	}
}

// The round trip of a fixed test: the returned author finds the implementer's code, fixes the test, and the fresh
// implement run, whose code already passes it, ends done without a change; its output is an empty commit on the
// fixed tests, which the check takes. Both returned jobs name the return.
func TestFixedTestReachesTheCheckThroughAnUnchangedDone(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 1\n"}), testWrong()},
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned, rerun := runs[1], runs[2], runs[3]
		if impl.Output == nil || returned.Output == nil {
			t.Fatalf("implement output %v and returned tests output %v, want both recorded", impl.Output, returned.Output)
		}
		wantReturn(t, out, runs[0].ID, "", "")
		wantReturn(t, out, impl.ID, "", "")
		wantReturn(t, out, returned.ID, contract.TestReturnSideAnswer, impl.ID)
		wantReturn(t, out, rerun.ID, contract.TestReturnSideRerun, impl.ID)
		equal(t, "the returned author's checkout", out.jobs[returned.ID].Repos[0].Checkout.Commit, impl.Output.Commit)
		equal(t, "the implementer's code in the author's checkout", out.found[returned.ID]["src/code.go"], "package main // 1\n")
		equal(t, "the fixed test in the rerun's checkout", out.found[rerun.ID][fixtureTest], "want 1\n")
		if exact := out.jobs[rerun.ID].Dev.ProtectedExact; !slices.Contains(exact, contract.RelPath(fixtureTest)) {
			t.Fatalf("rerun protected paths %q, want the fixed test among them", exact)
		}
		commit := wantEmptyCommit(t, repo, rerun, returned.Output.Commit)
		wantChecked(t, out, runs[4], rerun.ID, commit)
	})
}

// The live defect of task 5623: an implementer that holds 20 tests wrong names them all in one test_wrong, together far
// longer than one test name may be. The worker accepts that result, the run succeeds on test_wrong with no failure
// gate, and the returned author's published job carries the whole list and the evidence; its fix reaches the check.
func TestTwentyWrongTestsReachTheTestAuthorInOneReturn(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		wrong := testsWrong(20)
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 5\n"}), wrong},
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned := runs[1], runs[2]
		if impl.State != contract.StageRunStateSucceeded || impl.RoutingKey == nil || *impl.RoutingKey != "test_wrong" {
			t.Fatalf("implement %s(%s) on %v, want succeeded on test_wrong", impl.State, optional(impl.FailureClass), impl.RoutingKey)
		}
		for _, g := range out.detail.Gates {
			t.Errorf("gate %s (%s) opened, want none: the list fits its schema", g.ID, g.Kind)
		}
		wantReturn(t, out, returned.ID, contract.TestReturnSideAnswer, impl.ID)
		in := out.jobs[returned.ID].Spec.Agent.Inputs.StageResult
		if in == nil || in.StageRunID != impl.ID || in.RoutingKey != "test_wrong" {
			t.Fatalf("returned author's input %+v, want implement run %s's test_wrong", in, impl.ID)
		}
		got, err := json.Marshal(in.Body["test_wrong"])
		must(t, err)
		want, err := json.Marshal(wrong["test_wrong"])
		must(t, err)
		equal(t, "every disputed test in the author's input", string(got), string(want))
		wantChecked(t, out, runs[4], runs[3].ID, wantEmptyCommit(t, repo, runs[3], returned.Output.Commit))
	})
}

// test_right keeps the tests: the author changes nothing and records no output; the fresh implement run continues
// from its own recorded tree and, ending done unchanged, gives the check an empty commit on it.
func TestTestRightReachesTheCheckThroughAnUnchangedDone(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 2\n"}), testWrong()},
			{"write_tests", unchanged, testRight()},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned, rerun := runs[1], runs[2], runs[3]
		if returned.State != contract.StageRunStateSucceeded || returned.Output != nil {
			t.Fatalf("test_right run %s(%s) with output %v, want succeeded with none", returned.State,
				optional(returned.FailureClass), returned.Output)
		}
		wantReturn(t, out, rerun.ID, contract.TestReturnSideRerun, impl.ID)
		commit := wantEmptyCommit(t, repo, rerun, impl.Output.Commit)
		wantChecked(t, out, runs[4], rerun.ID, commit)
	})
}

// test_right on a changed tree is refused before anything is recorded: the author edited the protected test it says
// stands, so the run fails invalid_output with no output and no out ref, and implement never sees that edit; the
// ladder's one retry (task 8796) refused the same way opens the failure gate.
func TestTestRightWithAChangedTreeIsRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		answer := agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), testRight()}
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 3\n"}), testWrong()},
			answer, answer,
		}})
		runs, stages := runsOf(out.detail)
		if len(runs) < 3 || !slices.Equal(stages[:3], []contract.Key{"write_tests", "implement", "write_tests"}) {
			t.Fatalf("runs at %v, want write_tests, implement, write_tests first", stages)
		}
		refused := runs[2]
		if refused.State != contract.StageRunStateFailed || optional(refused.FailureClass) != string(contract.FailureClassInvalidOutput) ||
			refused.Output != nil {
			t.Fatalf("test_right on a changed tree %s(%s) with output %v, want failed(invalid_output) with none",
				refused.State, optional(refused.FailureClass), refused.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(refused.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		if slices.Contains(stages[3:], "implement") {
			t.Fatalf("runs at %v, want no implement run after the refused answer", stages)
		}
		if len(runs) != 4 {
			t.Fatalf("runs at %v, want the refused answer and its one retry", stages)
		}
		wantRetriedRefusal(t, out, repo, runs[2], runs[3], contract.FailureClassInvalidOutput, "changed")
	})
}

// A question asked while answering a return keeps it outstanding across the gate: the resumed author's fix still
// lets the fresh implement run end done unchanged and reach the check.
func TestQuestionDuringAReturnStillReachesTheCheck(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 4\n"}), testWrong()},
			{"write_tests", unchanged, asked()},
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "write_tests", "implement", "check")
		impl, resumed, rerun := runs[1], runs[3], runs[4]
		wantReturn(t, out, resumed.ID, contract.TestReturnSideAnswer, impl.ID)
		wantReturn(t, out, rerun.ID, contract.TestReturnSideRerun, impl.ID)
		if resumed.Output == nil {
			t.Fatal("the resumed author's fix recorded no output")
		}
		commit := wantEmptyCommit(t, repo, rerun, resumed.Output.Commit)
		wantChecked(t, out, runs[5], rerun.ID, commit)
	})
}

// A tests-only task (task 5979): the implementer finds the tests already pass and ends done without changing the
// tree, right after the tests or after tests written across a question. Its done is an empty commit on the newest
// tests output, never harvest_refused(no_change), the check passes on that commit and no job names a return.
func TestATestsOnlyTaskReachesTheCheckThroughAnUnchangedDone(t *testing.T) {
	t.Parallel()
	for _, gate := range []bool{false, true} {
		name := "right after the tests"
		if gate {
			name = "after tests across a question"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, "")
				steps := []agentStep{{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil}}
				if gate {
					steps = []agentStep{{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), asked()},
						{"write_tests", editFiles(map[string]string{"tests/second_test.go": "want 3\n"}), nil}}
				}
				steps = append(steps, agentStep{"implement", unchanged, nil})
				out := runReturnFlow(t, f, returnFlow{repo: repo, steps: steps})
				want := []contract.Key{"write_tests", "implement", "check"}
				if gate {
					want = append([]contract.Key{"write_tests"}, want...)
				}
				runs := wantStages(t, out.detail, want...)
				tests, impl := runs[len(runs)-3], runs[len(runs)-2]
				if tests.Output == nil {
					t.Fatal("the tests recorded no output")
				}
				wantReturn(t, out, impl.ID, "", "")
				commit := wantEmptyCommit(t, repo, impl, tests.Output.Commit)
				wantChecked(t, out, runs[len(runs)-1], impl.ID, commit)
			})
		})
	}
}
