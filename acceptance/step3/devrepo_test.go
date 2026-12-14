package step3_test

// dev.repo and dev.repo-lite through the pure core: fake runs report each stage's result, and the core routes them
// through bounded edges, gives a review the implement output and its diff base, and carries the tests' output into
// every implement job as protected.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

const (
	devSchema   = contract.OutputContract("faro/result.dev.v2")
	testsSchema = contract.OutputContract("faro/result.tests.v3")
	implSchema  = contract.OutputContract("faro/result.implement.v4")
	checkSchema = contract.OutputContract("faro/result.check.v1")
	// The three above carry found items since dev.repo v5 and dev.repo-lite v8, as review's schema does
	// (reviewSchemaOf); implSchema adds rerun since dev.repo v6 (dev.repo v5's result.implement.v2 is frozen in
	// testdata) and test_wrong's list of tests since dev.repo v7.
	// The schemas of earlier bundles, frozen in testdata: devV1Schema is dev.repo v1's and dev.repo-lite's up to v7,
	// testsV1Schema the test author's up to dev.repo v3 (before no_tests), and implV1Schema
	// and reviewV1Schema implement's and review's up to v4.
	devV1Schema    = contract.OutputContract("faro/result.dev.v1")
	testsV1Schema  = contract.OutputContract("faro/result.tests.v1")
	implV1Schema   = contract.OutputContract("faro/result.implement.v1")
	reviewV1Schema = contract.OutputContract("faro/result.review.v1")
)

// devWorld is a world over a shipped development type, its task on the one repo hostres.
type devWorld struct {
	*world
	ref contract.WorkTypeRef
}

// devTypeEnv is newEnv over the declaration raw (named name) with every shipped result schema, or the frozen copy in
// testdata of one no shipped declaration names any more (every schema of an earlier bundle) or the released copy
// shipped keeps of it, or one of extra (by
// schemas/<file>), and the rows a development type needs: the writable config, both build capacities and the
// test-author, reviewer and architect roles.
func devTypeEnv(t *testing.T, name string, raw []byte, extra map[string][]byte) (task.Env, contract.WorkTypeRef) {
	t.Helper()
	var decl struct {
		Stages []struct {
			Agent *struct {
				ResultSchema string `json:"result_schema"`
			} `json:"agent"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(raw, &decl); err != nil {
		t.Fatal(err)
	}
	all := shipped.AllSchemas(t)
	files := map[string][]byte{name + ".json": raw}
	for _, s := range decl.Stages {
		if s.Agent != nil {
			file := strings.TrimPrefix(s.Agent.ResultSchema, "faro/") + ".json"
			raw, ok := all["schemas/"+file]
			if own, isExtra := extra["schemas/"+file]; isExtra {
				raw, ok = own, true
			}
			if !ok {
				frozen, err := os.ReadFile(filepath.Join("testdata", file))
				switch {
				case err == nil:
					raw = frozen
				case errors.Is(err, os.ErrNotExist):
					// A schema only a released declaration still names (dev.repo v8's result.implement.v4).
					raw = shipped.ResultSchemaFile(t, "schemas/"+file)
				default:
					t.Fatal(err)
				}
			}
			files["schemas/"+file] = raw
		}
	}
	decls, err := worktype.Load(files)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	env := newEnv(t)
	env.Graph = decls[0].Graph
	env.Config.Harvest = &contract.ConfigHarvest{Gitleaks: "/usr/local/bin/gitleaks",
		MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152, MinFreeMiB: 2048}
	env.Config.Git = &contract.ConfigGit{CredentialHelper: "/bin/false",
		Author: &contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"}}
	for _, key := range []string{"agent-build", "check"} {
		env.Config.Capacity[key] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	}
	for _, role := range []string{"test-author", "reviewer", "architect"} {
		env.Config.Roles[role] = env.Config.Roles["research"]
	}
	return env, decls[0].Ref
}

// newDevWorld drives a task of the shipped declaration name.
func newDevWorld(t *testing.T, name string) *devWorld {
	t.Helper()
	return newDevWorldOf(t, name, shipped.WorkType(t, name))
}

// newDevWorldV8 drives a task pinned to dev.repo v8 as released, the version whose implementer may not change the
// tests' output and whose exhausted bounds open failure gates: a task pinned to it keeps those rules after v9 ships.
func newDevWorldV8(t *testing.T) *devWorld {
	t.Helper()
	return newDevWorldOf(t, "dev.repo", shipped.Released(t, "dev.repo", 8))
}

func newDevWorldOf(t *testing.T, name string, raw []byte) *devWorld {
	t.Helper()
	return newDevWorldWith(t, name, raw, nil)
}

// newDevWorldWith drives a task of the declaration raw, named name, whose stages may name the result schemas of
// extra (by schemas/<file>) beside the shipped ones.
func newDevWorldWith(t *testing.T, name string, raw []byte, extra map[string][]byte) *devWorld {
	t.Helper()
	env, ref := devTypeEnv(t, name, raw, extra)
	return &devWorld{world: newWorldEnv(t, env), ref: ref}
}

// submit submits the task on hostres and claims its entry stage, returning the entry's first run.
func (d *devWorld) submit() contract.UUID {
	d.t.Helper()
	in := d.submitted()
	p := in.Payload.(contract.EventPayloadTaskSubmitted)
	p.WorkType, p.Spec.WorkType = d.ref, d.ref.Name
	p.Spec.Repos = []contract.TaskRepo{{RepoID: "hostres", Kind: contract.RepoKindPrimary}}
	in.Payload = p
	d.accept(in)
	d.advance(time.Second)
	d.accept(d.claimed(d.env.Graph.Entry()))
	return d.last()
}

// admit admits run, a deliver or integrate run holding the task's repo, and returns its start job.
func (d *devWorld) admit(run contract.UUID) contract.Job {
	d.t.Helper()
	d.advance(time.Second)
	if k := d.run(run).Kind; k == contract.StageKindDeliver || k == contract.StageKindIntegrate {
		return startJob(d.t, d.accept(d.admittedHolding(run, "hostres")))
	}
	return startJob(d.t, d.accept(d.admitted(run, false)))
}

// finish starts run and ends it succeeded with the result (schema, key, body), recording out when it is not nil.
func (d *devWorld) finish(run contract.UUID, schema contract.OutputContract, key contract.StageOutcome, body map[string]any,
	out *contract.StageOutput) result {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	in := d.endedWith(run, schema, key, body)
	if out != nil {
		p := in.Payload.(contract.EventPayloadStageRunEnded)
		p.Result.Output = out
		in.Payload = p
	}
	return d.accept(in)
}

// next is the run the last input created at stage, failing when it created none there.
func (d *devWorld) next(after contract.UUID, stage contract.Key) contract.UUID {
	d.t.Helper()
	id := d.last()
	if id == after || d.run(id).Stage != stage {
		d.t.Fatalf("after run %s the newest run is %s at %s, want a new %s run\nhistory:\n%s",
			after, id, d.run(id).Stage, stage, strings.Join(d.log, "\n"))
	}
	return id
}

// sha is a 40-digit commit id of one repeated hex digit.
func sha(digit string) contract.GitSHA { return contract.GitSHA(strings.Repeat(digit, 40)) }

// output is a recorded output of run on hostres from base to commit.
func output(run contract.UUID, base, commit contract.GitSHA) *contract.StageOutput {
	return &contract.StageOutput{RepoID: "hostres", Base: base, Commit: commit, Ref: "refs/faro/out/" + hex(run)}
}

func devBody(status string) map[string]any {
	body := map[string]any{"status": status, "title": "Fixture change", "summary": "Changed the fixture.",
		"changes_md": "One change.", "checks": []any{}, "question": nil, "found": []any{}}
	if status == "blocked" {
		body["question"] = question()
	}
	return body
}

func question() map[string]any {
	return map[string]any{"text": "Which repo is meant?", "default_option": "theirs",
		"options": []any{map[string]any{"id": "ours", "label": "Ours"}, map[string]any{"id": "theirs", "label": "Theirs"}}}
}

func checkBody(status string, commit contract.GitSHA) map[string]any {
	exit := any(0)
	if status == "failed" {
		exit = 3
	}
	return map[string]any{"status": status, "commit": string(commit),
		"image": "localhost/faro-toolchain@sha256:" + strings.Repeat("7", 64), "argv": []any{"make", "check"},
		"exit_code": exit, "signal": nil, "timed_out": false, "output_bytes": 12, "truncated": false,
		"log_tail": "FAIL pkg 0.01s\n"}
}

// finding is one typed review finding.
func finding(path string, line int, severity, message string) map[string]any {
	return map[string]any{"path": path, "line": line, "severity": severity, "message": message}
}

func reviewBody(status string, findings ...map[string]any) map[string]any {
	list := []any{}
	for _, f := range findings {
		list = append(list, f)
	}
	body := map[string]any{"status": status, "summary": "Reviewed against every criterion.", "findings": list, "question": nil,
		"found": []any{}}
	if status == "blocked" {
		body["question"] = question()
	}
	return body
}

// localBranchBody is a local-branch delivery of commit.
func localBranchBody(commit contract.GitSHA) map[string]any {
	return map[string]any{"target": "local-branch", "status": "delivered", "ref": "faro/7-fixture-change",
		"commit": string(commit), "recovered": false, "rejection": nil, "detail": nil}
}

// stageResultFrom requires job's typed stage input to be run's stored result of stage and key.
func stageResultFrom(t *testing.T, job contract.Job, run contract.UUID, stage contract.Key, key contract.StageOutcome) {
	t.Helper()
	got := job.Spec.Agent.Inputs.StageResult
	if got == nil || got.StageRunID != run || got.Stage != stage || got.RoutingKey != key {
		t.Fatalf("stage input %+v, want run %s's %s result from %s", got, run, key, stage)
	}
}

// edgeBoundGate requires the task blocked on one open failure gate opened by an exhausted edge on run.
func edgeBoundGate(t *testing.T, w *world, run contract.UUID, words ...string) contract.GateRecord {
	t.Helper()
	g := w.openGate()
	if g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != run ||
		g.Context.Source != contract.ContextSourceEdgeBound || g.Context.StageRunID == nil || *g.Context.StageRunID != run {
		t.Fatalf("open gate %+v, want a failure gate on run %s with context source edge_bound\nhistory:\n%s",
			g, run, strings.Join(w.log, "\n"))
	}
	w.mustTask(contract.TaskStateBlocked)
	for _, word := range words {
		if !strings.Contains(g.Question, word) {
			t.Errorf("gate question %q does not name %q", g.Question, word)
		}
	}
	return *g
}

// retryGate answers the open gate retry and claims the stage the task is queued at, returning its new run.
func (d *devWorld) retryGate(stage contract.Key) contract.UUID {
	d.t.Helper()
	d.advance(time.Minute)
	d.accept(d.answered(d.openGate().ID, "retry", reviewer))
	d.mustTask(contract.TaskStateQueued)
	if cur := d.task().CurrentStage; cur == nil || *cur != stage {
		d.t.Fatalf("queued at %v, want %s, the stage whose run opened the gate", cur, stage)
	}
	d.advance(time.Second)
	d.accept(d.claimed(stage))
	return d.next("", stage)
}

// A bounded edge counts the task's runs of its stage that ended on its outcome: dev.repo-lite's first two failed
// checks each go back to implement, which takes the check's result as input and continues from its own newest
// output; the third opens a failure gate on that check run. A retry runs the check again, and since the bound is the
// task's, its next failure opens the gate again.
func TestBoundedEdgeCountsTraversalsThenOpensItsGate(t *testing.T) {
	d := newDevWorld(t, "dev.repo-lite")
	impl := d.submit()
	d.admit(impl)
	out := output(impl, sha("0"), sha("1"))
	d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
	for round, digit := range []string{"2", "3"} {
		check := d.next(impl, "check")
		wantCheckout(t, d.admit(check), out.Commit, impl)
		d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
		if g := d.openGate(); g != nil {
			t.Fatalf("failed check %d of a bound of 2 opened gate %+v", round+1, *g)
		}
		next := d.next(check, "implement")
		job := d.admit(next)
		stageResultFrom(t, job, check, "check", contract.StageOutcomeFailed)
		wantCheckout(t, job, out.Commit, impl)
		impl, out = next, output(next, out.Commit, sha(digit))
		d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
	}
	third := d.next(impl, "check")
	d.admit(third)
	r := d.finish(third, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the third failed check created %d runs, want none past the bound", len(created))
	}
	edgeBoundGate(t, d.world, third, "check", "failed", "2")

	again := d.retryGate("check")
	wantCheckout(t, d.admit(again), out.Commit, impl)
	d.finish(again, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
	edgeBoundGate(t, d.world, again)
}

// A bound may end the task instead of opening a gate: dev.repo-lite whose second failed check ends it gave_up.
func TestExhaustedEdgeMayEndTheTask(t *testing.T) {
	var decl map[string]any
	if err := json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &decl); err != nil {
		t.Fatal(err)
	}
	for _, e := range decl["edges"].([]any) {
		if m := e.(map[string]any); m["from"] == "check" && m["on"] == "failed" {
			m["max_traversals"], m["exhausted"] = 1, map[string]any{"gate": nil, "end": "gave_up"}
		}
	}
	decl["terminal_outcomes"] = []any{"checked", "gave_up"}
	d := newDevWorldOf(t, "dev.repo-lite", mustJSON(t, decl))
	impl := d.submit()
	for i, digit := range []string{"1", "2"} {
		d.admit(impl)
		d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), output(impl, sha("0"), sha(digit)))
		check := d.next(impl, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha(digit)), nil)
		if i == 0 {
			impl = d.next(check, "implement")
		}
	}
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "gave_up")
	if len(d.state.Gates) != 0 {
		t.Fatalf("gates %+v, want none: the bound ends the task", d.state.Gates)
	}
}

// devToReview drives dev.repo through tests written (B0 → T1), code done (T1 → I1) and a passing check, returning the
// runs and the review run they lead to.
func devToReview(t *testing.T, d *devWorld) (tests, impl, check, review contract.UUID) {
	t.Helper()
	tests = d.submit()
	first := d.admit(tests)
	equal(t, "write_tests workspace", first.WorkspaceKind, contract.WorkspaceKindRwMain)
	if first.Repos[0].Checkout != nil {
		t.Fatalf("write_tests checkout %+v, want none: it starts at the main pin", first.Repos[0].Checkout)
	}
	if first.Dev == nil || !writesProtected(first) {
		t.Fatalf("write_tests job dev %+v, want writes_protected_paths: the test author writes the acceptance suite", first.Dev)
	}
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl = d.next(tests, "implement")
	d.admit(impl)
	d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("1"), sha("2")))
	check = d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	return tests, impl, check, d.next(check, "review")
}

// The review reads implement's output read-only and is told the task's diff base, the commit write_tests started
// from, so it sees the tests and the code together against main.
func TestReviewJobChecksOutTheImplementOutputWithItsDiffBase(t *testing.T) {
	d := newDevWorldV8(t)
	_, impl, _, review := devToReview(t, d)
	job := d.admit(review)
	equal(t, "review workspace", job.WorkspaceKind, contract.WorkspaceKindRoMain)
	wantCheckout(t, job, sha("2"), impl)
	if base := job.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("review diff base %v, want %s, the base of write_tests' output", base, sha("b"))
	}
	if job.Dev != nil {
		t.Fatalf("review job dev %+v, want none on a read-only stage", *job.Dev)
	}
	if !slices.Equal(job.Spec.Agent.Permissions, []contract.Permission{contract.PermissionRo}) {
		t.Fatalf("review permissions %v, want ro", job.Spec.Agent.Permissions)
	}
	stageResultFrom(t, job, impl, "implement", contract.StageOutcomeDone)
}

// writesProtected is whether job's dev block lets the run change the repo contract's protected paths.
func writesProtected(job contract.Job) bool {
	return job.Dev != nil && job.Dev.WritesProtectedPaths != nil && *job.Dev.WritesProtectedPaths
}

// Every implement job carries write_tests' output as protected, whatever its own checkout continues from, and never
// writes the repo contract's protected paths itself.
func TestImplementJobCarriesTheTestsOutput(t *testing.T) {
	d := newDevWorldV8(t)
	tests := d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	want := []contract.ProtectedOutput{{Stage: "write_tests", FromRun: tests, Base: sha("b"), Commit: sha("1")}}
	protects := func(job contract.Job) {
		t.Helper()
		if job.Dev == nil || !slices.Equal(job.Dev.ProtectedOutputs, want) {
			t.Fatalf("implement job dev %+v, want protected outputs %+v", job.Dev, want)
		}
		if len(job.Dev.ProtectedExact) != 0 {
			t.Fatalf("start job protected paths %q, want none before Prepare", job.Dev.ProtectedExact)
		}
		if writesProtected(job) {
			t.Fatal("implement job writes the repo's protected paths, want only write_tests to")
		}
	}

	impl := d.next(tests, "implement")
	job := d.admit(impl)
	protects(job)
	wantCheckout(t, job, sha("1"), tests)
	stageResultFrom(t, job, tests, "write_tests", contract.StageOutcomeDone)
	d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)

	again := d.next(check, "implement")
	job = d.admit(again)
	protects(job)
	wantCheckout(t, job, sha("2"), impl)
	stageResultFrom(t, job, check, "check", contract.StageOutcomeFailed)
}

// A test author that asks a question after writing test A, then writes test B once answered, leaves two outputs whose
// own diffs are A and B alone; the implement job carries both, oldest first, so A stays protected across the gate.
func TestImplementProtectsEveryTestsOutputAcrossAGate(t *testing.T) {
	d := newDevWorldV8(t)
	asked := d.submit()
	d.admit(asked)
	d.finish(asked, testsSchema, contract.StageOutcomeBlocked, testsBody("blocked"), output(asked, sha("b"), sha("1")))
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindDecision {
		t.Fatalf("open gate %+v, want write_tests' decision gate", g)
	}
	d.advance(time.Minute)
	d.accept(d.answered(g.ID, "ours", reviewer))
	d.advance(time.Second)
	d.accept(d.claimed("write_tests"))
	resumed := d.next(asked, "write_tests")
	job := d.admit(resumed)
	wantCheckout(t, job, sha("1"), asked)
	if !writesProtected(job) {
		t.Fatal("resumed write_tests job no longer writes the repo's protected paths")
	}
	d.finish(resumed, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(resumed, sha("1"), sha("2")))

	impl := d.next(resumed, "implement")
	job = d.admit(impl)
	want := []contract.ProtectedOutput{
		{Stage: "write_tests", FromRun: asked, Base: sha("b"), Commit: sha("1")},
		{Stage: "write_tests", FromRun: resumed, Base: sha("1"), Commit: sha("2")},
	}
	if job.Dev == nil || !slices.Equal(job.Dev.ProtectedOutputs, want) {
		t.Fatalf("implement job dev %+v, want every write_tests output protected %+v", job.Dev, want)
	}
	wantCheckout(t, job, sha("2"), resumed)
}

// A scripted dev.repo task: tests, code, a passing check, a review asking for changes, code again on top of the
// first, a passing check, an approving review, a delivery from the newest check and a landing of that check's commit,
// ending landed.
func TestDevRepoWalksTestsImplementCheckReviewDeliver(t *testing.T) {
	d := newDevWorldV8(t)
	_, impl, _, review := devToReview(t, d)
	d.admit(review)
	changes := reviewBody("changes", finding("core/task/apply.go", 42, "blocking", "The bound is never read."))
	d.finish(review, reviewSchemaOf(d), "changes", changes, nil)

	second := d.next(review, "implement")
	job := d.admit(second)
	stageResultFrom(t, job, review, "review", "changes")
	sameJSON(t, "review findings as input", job.Spec.Agent.Inputs.StageResult.Body["findings"], changes["findings"])
	wantCheckout(t, job, sha("2"), impl)
	d.finish(second, implSchema, contract.StageOutcomeDone, implBody("done"), output(second, sha("2"), sha("3")))
	check := d.next(second, "check")
	wantCheckout(t, d.admit(check), sha("3"), second)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	again := d.next(check, "review")
	wantCheckout(t, d.admit(again), sha("3"), second)
	d.finish(again, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)

	deliver := d.next(again, "deliver")
	dj := d.admit(deliver)
	if dj.Spec.Deliver == nil || dj.Spec.Deliver.SourceStageRunID != check {
		t.Fatalf("deliver job %+v, want the newest check %s as its source", dj.Spec.Deliver, check)
	}
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(sha("3")), nil)
	d.mustTask(contract.TaskStateRunning)
	integ := d.next(deliver, "integrate")
	wantCheckout(t, d.admit(integ), sha("3"), check)
	d.finish(integ, integrateSchema, contract.StageOutcomeLanded, integrateBody("landed", sha("e"), sha("f")), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	var stages []contract.Key
	for _, r := range d.state.Runs {
		stages = append(stages, r.Record.Stage)
	}
	if want := []contract.Key{"write_tests", "implement", "check", "review", "implement", "check", "review", "deliver",
		"integrate"}; !slices.Equal(stages, want) {
		t.Fatalf("runs %v, want %v", stages, want)
	}
}

// The review returns the change at most twice; the third changes opens a failure gate on that review, and a retry
// runs a fresh review of the same output. A blocked review asks its question, and the answer runs the review again.
func TestReviewChangesAreBoundedAndBlockedAsks(t *testing.T) {
	t.Run("changes three times", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, impl, _, review := devToReview(t, d)
		for round, digit := range []string{"3", "4"} {
			d.admit(review)
			d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", round+1, "blocking", "Wrong.")), nil)
			next := d.next(review, "implement")
			d.admit(next)
			d.finish(next, implSchema, contract.StageOutcomeDone, implBody("done"), output(next, sha("2"), sha(digit)))
			impl = next
			check := d.next(next, "check")
			d.admit(check)
			d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha(digit)), nil)
			review = d.next(check, "review")
		}
		d.admit(review)
		d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", 3, "blocking", "Still wrong.")), nil)
		edgeBoundGate(t, d.world, review, "review", "changes", "2")

		fresh := d.retryGate("review")
		job := d.admit(fresh)
		wantCheckout(t, job, sha("4"), impl)
		equal(t, "retried review session", job.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeNew)
	})
	t.Run("blocked asks", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, impl, _, review := devToReview(t, d)
		d.admit(review)
		d.finish(review, reviewSchemaOf(d), contract.StageOutcomeBlocked, reviewBody("blocked"), nil)
		g := d.openGate()
		if g == nil || g.Kind != contract.GateKindDecision || g.Question != "Which repo is meant?" ||
			g.Context.Source != contract.ContextSourceAgentBlocked {
			t.Fatalf("open gate %+v, want the review's decision gate", g)
		}
		d.advance(time.Minute)
		d.accept(d.answered(g.ID, "ours", reviewer))
		d.mustTask(contract.TaskStateQueued)
		d.advance(time.Second)
		d.accept(d.claimed("review"))
		again := d.next(review, "review")
		job := d.admit(again)
		if a := job.Spec.Agent.Inputs.GateAnswer; a == nil || a.Option != "ours" {
			t.Fatalf("resumed review gate answer %+v, want ours", a)
		}
		wantCheckout(t, job, sha("2"), impl)
	})
}

// unfound is body as a schema before found items had it: the same members without found.
func unfound(body map[string]any) map[string]any {
	delete(body, "found")
	return body
}
