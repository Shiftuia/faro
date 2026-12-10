package step3_test

// The integrate stage through the pure core (task 2260): the shipped dev.repo v3 runs integrate after its delivery,
// holding the task's repo lease, on the commit the newest check passed with the task's diff base. landed ends the
// task landed and skipped (a repo contract that opts out) ends it checked; a conflict or a red check after the merge
// goes back to implement once with the integrate result as its input, and the second time opens a failure gate. A
// task pinned to v2 ends checked at its delivery.

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

const integrateSchema = contract.OutputContractFaroResultIntegrateV2

// implSummary is the summary of the walk's implement results: the integrate job's commit message carries it, never
// the tests' or the review's.
const implSummary = "Implemented the landing in one squash."

// mergedCheck is the check verdict of an integrate result, exiting exit with tail as its log and failLines as the go
// test FAIL lines of its whole output.
func mergedCheck(exit int, tail string, failLines ...any) map[string]any {
	return map[string]any{"image": "localhost/faro-toolchain@sha256:" + strings.Repeat("7", 64), "argv": []any{"make", "check"},
		"exit_code": exit, "signal": nil, "timed_out": false, "output_bytes": len(tail), "truncated": false, "log_tail": tail,
		"fail_lines": append([]any{}, failLines...)}
}

// conflictPaths and redTail are the typed evidence of a conflict and of a red check after the merge.
var conflictPaths = []any{"core/task/apply.go", "db/migrations/0006_integrate.sql"}

const redTail = "--- FAIL: TestMergedTree (0.01s)\n    merged_test.go:12: migration 0006 is taken twice\nFAIL\n"

// integrateBody is a faro/result.integrate.v2 body of status on main; commit is the landed or merged commit.
func integrateBody(status string, main contract.GitSHA, commit contract.GitSHA) map[string]any {
	body := map[string]any{"status": status, "main": string(main), "commit": nil, "attempts": 1,
		"paths": []any{}, "archived": []any{}, "check": nil}
	switch status {
	case "landed":
		body["commit"], body["check"] = string(commit), mergedCheck(0, "ok  \tfixture\t0.010s\n")
	case "failed":
		body["commit"], body["check"] = string(commit), mergedCheck(3, redTail, "--- FAIL: TestMergedTree (0.01s)", "FAIL")
	case "conflict":
		body["paths"] = conflictPaths
	}
	return body
}

// implDone is a done implement result carrying implSummary.
func implDone() map[string]any {
	body := implBody("done")
	body["summary"] = implSummary
	return body
}

// landedThrough drives implement run impl (from base to commit) through a passing check, an approving review and a
// local-branch delivery of commit, returning the check run and the integrate run the delivery leads to.
func landedThrough(t *testing.T, d *devWorld, impl contract.UUID, base, commit contract.GitSHA) (check, integ contract.UUID) {
	t.Helper()
	d.admit(impl)
	d.finish(impl, implSchema, contract.StageOutcomeDone, implDone(), output(impl, base, commit))
	check = d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", commit), nil)
	review := d.next(check, "review")
	d.admit(review)
	d.finish(review, reviewSchema, "approve", reviewBody("approve"), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(commit), nil)
	d.mustTask(contract.TaskStateRunning)
	return check, d.next(deliver, "integrate")
}

// toIntegrate drives the shipped dev.repo from tests (B → 1) and code (1 → 2) to its first integrate run.
func toIntegrate(t *testing.T, d *devWorld) (tests, impl, check, integ contract.UUID) {
	t.Helper()
	tests = d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl = d.next(tests, "implement")
	check, integ = landedThrough(t, d, impl, sha("1"), sha("2"))
	return tests, impl, check, integ
}

// stagesOf lists the task's runs by stage, oldest first.
func stagesOf(d *devWorld) []contract.Key {
	var stages []contract.Key
	for _, r := range d.state.Runs {
		stages = append(stages, r.Record.Stage)
	}
	return stages
}

// The shipped dev.repo is version 7 (version 6 plus a test_wrong listing every wrong test): integrate follows deliver, kind integrate with the check's capacity, holding the
// task's repo lease, its input the check; implement takes integrate's result as input; landed ends landed, skipped
// ends checked, and conflict and failed each go back to implement once, then open a failure gate; implement's rerun
// goes to integrate again, unbounded itself since the integrate return it answers is bounded.
func TestShippedDevRepoIntegratesAfterItsDelivery(t *testing.T) {
	var decl contract.WorkType
	if err := json.Unmarshal(shipped.WorkType(t, "dev.repo"), &decl); err != nil {
		t.Fatal(err)
	}
	equal(t, "dev.repo version", decl.Version, 7)
	var ids []contract.Key
	stages := map[contract.Key]contract.WorkTypeStage{}
	for _, s := range decl.Stages {
		ids = append(ids, s.ID)
		stages[s.ID] = s
	}
	if want := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate"}; !slices.Equal(ids, want) {
		t.Fatalf("stages %v, want %v", ids, want)
	}
	integ := stages["integrate"]
	equal(t, "integrate kind", integ.Kind, contract.StageKindIntegrate)
	equal(t, "integrate capacity", integ.Capacity, contract.Key("check"))
	if l := integ.RepoLease; l == nil || l.From != "task_primary" || l.RepoID != nil {
		t.Fatalf("integrate repo lease %+v, want the task's primary repo", l)
	}
	if !slices.Equal(integ.InputFrom, []contract.Key{"check"}) {
		t.Fatalf("integrate input_from %v, want [check]", integ.InputFrom)
	}
	if integ.Integrate == nil || integ.Integrate.Image != "repo-toolchain" || len(integ.Integrate.Params) != 0 ||
		integ.Agent != nil || integ.Deliver != nil || integ.Check != nil {
		t.Fatalf("integrate stage %+v, want the integrate sub-object alone on repo-toolchain with no params", integ)
	}
	if !slices.Contains(stages["implement"].InputFrom, "integrate") {
		t.Fatalf("implement input_from %v, want integrate among them: its result is the evidence", stages["implement"].InputFrom)
	}

	type route struct {
		stage, gate, end string
		bound            int
		exhaustedGate    string
	}
	edges := map[[2]string]route{}
	for _, e := range decl.Edges {
		r := route{stage: optional(e.To.Stage), gate: optional(e.To.Gate), end: optional(e.To.End)}
		if e.MaxTraversals != nil {
			r.bound = *e.MaxTraversals
		}
		if e.Exhausted != nil {
			r.exhaustedGate = optional(e.Exhausted.Gate)
		}
		edges[[2]string{string(e.From), string(e.On)}] = r
	}
	for on, want := range map[[2]string]route{
		{"deliver", "delivered"}:  {stage: "integrate"},
		{"deliver", "rejected"}:   {gate: "failure"},
		{"integrate", "landed"}:   {end: "landed"},
		{"integrate", "skipped"}:  {end: "checked"},
		{"integrate", "conflict"}: {stage: "implement", bound: 1, exhaustedGate: "failure"},
		{"integrate", "failed"}:   {stage: "implement", bound: 1, exhaustedGate: "failure"},
		{"implement", "rerun"}:    {stage: "integrate"},
	} {
		if got, ok := edges[on]; !ok || got != want {
			t.Errorf("edge %s on %s = %+v (declared %v), want %+v", on[0], on[1], got, ok, want)
		}
	}
	outcomes := slices.Clone(decl.TerminalOutcomes)
	slices.Sort(outcomes)
	if !slices.Equal(outcomes, []contract.OutcomeCode{"checked", "landed"}) {
		t.Fatalf("terminal outcomes %v, want checked and landed", decl.TerminalOutcomes)
	}
	// The declaration loads with every shipped result schema it names.
	newDevWorld(t, "dev.repo")
}

func optional[T ~string](v *T) string {
	if v == nil {
		return ""
	}
	return string(*v)
}

// After the delivery the task runs integrate, admitted only holding the task's repo lease; its job lands the commit the
// newest check passed, diffed from the task's oldest base, with the check's own part, Faro's author, a message of the
// task title, implement's summary and the task's seq, and the delivered branch to delete.
func TestIntegrateJobLandsTheCheckedCommitHoldingTheRepoLease(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, check, integ := toIntegrate(t, d)
	rec := d.run(integ)
	equal(t, "integrate run kind", rec.Kind, contract.StageKindIntegrate)
	d.advance(time.Second)
	d.reject(d.admitted(integ, false), contract.RejectReasonInvalidTransition)

	job := d.admit(integ)
	equal(t, "kind", job.Kind, contract.StageKindIntegrate)
	equal(t, "workspace", job.WorkspaceKind, contract.WorkspaceKindRwMain)
	equal(t, "interruptible", job.Interruptible, false)
	equal(t, "capacity", job.Capacity.Key, contract.Key("check"))
	if len(job.Repos) != 1 || job.Repos[0].RepoID != "hostres" {
		t.Fatalf("repos %+v, want the task's one repo", job.Repos)
	}
	wantCheckout(t, job, sha("2"), check)
	if base := job.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("diff base %v, want %s, the base of the task's oldest output", base, sha("b"))
	}
	spec := job.Spec
	if spec.Type != contract.JobSpecTypeIntegrate || spec.Integrate == nil || spec.Agent != nil || spec.Deliver != nil || spec.Check != nil {
		t.Fatalf("spec %+v, want the integrate part alone", spec)
	}
	equal(t, "check image", spec.Integrate.Check.Image, "repo-toolchain")
	task := d.task()
	want := task.Spec.Title + "\n\n" + implSummary + "\n\nfaro task #" + strconv.FormatInt(int64(task.Seq), 10)
	equal(t, "commit message", spec.Integrate.Message, want)
	if b := spec.Integrate.TaskBranch; b == nil || *b != "faro/7-fixture-change" {
		t.Fatalf("task branch %v, want the delivered ref faro/7-fixture-change", b)
	}
	if job.Dev == nil || job.Dev.Harvest.Author != *d.env.Config.Git.Author {
		t.Fatalf("job dev %+v, want Faro's commit author", job.Dev)
	}
}

// A landing ends the task landed after six runs, one of each stage.
func TestALandingEndsTheTaskLanded(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, _, integ := toIntegrate(t, d)
	d.admit(integ)
	d.finish(integ, integrateSchema, contract.StageOutcomeLanded, integrateBody("landed", sha("e"), sha("f")), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	if len(d.state.Gates) != 0 {
		t.Fatalf("gates %+v, want none", d.state.Gates)
	}
	if want := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate"}; !slices.Equal(stagesOf(d), want) {
		t.Fatalf("runs %v, want %v", stagesOf(d), want)
	}
}

// A repo contract with integrate = "none" makes integrate end skipped, and the task ends checked as before.
func TestARepoThatOptsOutEndsTheTaskChecked(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, _, integ := toIntegrate(t, d)
	d.admit(integ)
	d.finish(integ, integrateSchema, contract.StageOutcomeSkipped, integrateBody("skipped", sha("e"), ""), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "checked")
}

// returnsToImplement requires the run after integ to be implement, its input integ's whole result routed key, its
// checkout the newest implement output and the tests' output still protected.
func returnsToImplement(t *testing.T, d *devWorld, tests, integ, impl contract.UUID, commit contract.GitSHA,
	key contract.StageOutcome, body map[string]any) contract.UUID {
	t.Helper()
	if g := d.openGate(); g != nil {
		t.Fatalf("the first %s opened gate %+v, want a return to implement", key, *g)
	}
	d.mustTask(contract.TaskStateRunning)
	next := d.next(integ, "implement")
	job := d.admit(next)
	stageResultFrom(t, job, integ, "integrate", key)
	sameJSON(t, "integrate result as implement's input", job.Spec.Agent.Inputs.StageResult.Body, body)
	wantCheckout(t, job, commit, impl)
	protected := []contract.ProtectedOutput{{Stage: "write_tests", FromRun: tests, Base: sha("b"), Commit: sha("1")}}
	if job.Dev == nil || !slices.Equal(job.Dev.ProtectedOutputs, protected) {
		t.Fatalf("returned implement job dev %+v, want the tests' output protected", job.Dev)
	}
	return next
}

// A conflict goes back to implement with the conflicting paths and main's commit as its input, continuing from its
// own output; the change, rebased and checked again, conflicts a second time and that opens a failure gate on the
// second integrate run.
func TestAConflictReturnsToImplementOnceThenOpensAGate(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests, impl, _, integ := toIntegrate(t, d)
	d.admit(integ)
	body := integrateBody("conflict", sha("e"), "")
	d.finish(integ, integrateSchema, contract.StageOutcomeConflict, body, nil)
	again := returnsToImplement(t, d, tests, integ, impl, sha("2"), contract.StageOutcomeConflict, body)

	d.finish(again, implSchema, contract.StageOutcomeDone, implDone(), output(again, sha("2"), sha("3")))
	check := d.next(again, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	review := d.next(check, "review")
	d.admit(review)
	d.finish(review, reviewSchema, "approve", reviewBody("approve"), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(sha("3")), nil)
	second := d.next(deliver, "integrate")
	job := d.admit(second)
	wantCheckout(t, job, sha("3"), check)
	if base := job.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("second integrate diff base %v, want the task's oldest base %s", base, sha("b"))
	}
	r := d.finish(second, integrateSchema, contract.StageOutcomeConflict, integrateBody("conflict", sha("d"), ""), nil)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the second conflict created %d runs, want none past the bound", len(created))
	}
	edgeBoundGate(t, d.world, second, "integrate", "conflict", "1")
}

// A red check on the merged tree goes back to implement with the check's output and the merged commit as its input;
// the second red check after a merge opens a failure gate.
func TestARedCheckAfterTheMergeReturnsToImplementOnceThenOpensAGate(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests, impl, _, integ := toIntegrate(t, d)
	d.admit(integ)
	body := integrateBody("failed", sha("e"), sha("c"))
	d.finish(integ, integrateSchema, contract.StageOutcomeFailed, body, nil)
	// The whole result, the merged tree's log tail (redTail) and commit included, is implement's input.
	again := returnsToImplement(t, d, tests, integ, impl, sha("2"), contract.StageOutcomeFailed, body)

	d.finish(again, implSchema, contract.StageOutcomeDone, implDone(), output(again, sha("2"), sha("3")))
	c2 := d.next(again, "check")
	d.admit(c2)
	d.finish(c2, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	review := d.next(c2, "review")
	d.admit(review)
	d.finish(review, reviewSchema, "approve", reviewBody("approve"), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(sha("3")), nil)
	second := d.next(deliver, "integrate")
	d.admit(second)
	d.finish(second, integrateSchema, contract.StageOutcomeFailed, integrateBody("failed", sha("e"), sha("4")), nil)
	edgeBoundGate(t, d.world, second, "integrate", "failed", "1")
}

// An integrate run whose result is not a fitting faro/result.integrate.v2 is unfit: failed(invalid_output), no result
// kept, a failure gate and nothing landed.
func TestAnUnfitIntegrateResultFailsInvalidOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema contract.OutputContract
		key    contract.StageOutcome
		body   map[string]any
	}{
		{"a check verdict", checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2"))},
		{"a conflict naming no path", integrateSchema, contract.StageOutcomeConflict, func() map[string]any {
			b := integrateBody("conflict", sha("e"), "")
			b["paths"] = []any{}
			return b
		}()},
		{"a status its routing key disagrees with", integrateSchema, contract.StageOutcomeLanded,
			integrateBody("skipped", sha("e"), "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorld(t, "dev.repo")
			_, _, _, integ := toIntegrate(t, d)
			d.admit(integ)
			d.finish(integ, tc.schema, tc.key, tc.body, nil)
			wantInvalidOutput(t, d, integ)
		})
	}
}

// A task pinned to dev.repo v2 (the bundle as released before integrate) ends checked at its delivery, its outcome
// the local branch at the checked commit, and never runs integrate.
func TestDevRepoV2TasksEndCheckedAtTheirDelivery(t *testing.T) {
	raw, err := os.ReadFile("testdata/dev.repo.v2.json")
	if err != nil {
		t.Fatal(err)
	}
	d := newDevWorldOf(t, "dev.repo", raw)
	tests := d.submit()
	d.admit(tests)
	d.finish(tests, testsV1Schema, contract.StageOutcomeDone, unfound(testsBody("done")), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	d.admit(impl)
	d.finish(impl, implV1Schema, contract.StageOutcomeDone, unfound(implDone()), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	review := d.next(check, "review")
	d.admit(review)
	d.finish(review, reviewV1Schema, "approve", unfound(reviewBody("approve")), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(sha("2")), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "checked")
	if ref := d.task().Outcome.DeliveryRef; ref == nil || *ref != "faro/7-fixture-change@"+string(sha("2")) {
		t.Fatalf("delivery ref %v, want the local branch at the checked commit", ref)
	}
	if want := []contract.Key{"write_tests", "implement", "check", "review", "deliver"}; !slices.Equal(stagesOf(d), want) {
		t.Fatalf("runs %v, want %v", stagesOf(d), want)
	}
}
