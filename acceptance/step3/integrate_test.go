package step3_test

// The integrate stage through the pure core (task 2260; reuse and the merged check, task 48775): dev.repo runs
// integrate after its delivery, holding the task's repo lease and only the light capacity, on the commit the newest
// check passed with the task's diff base. Integrate runs no check: landed reuses the passed check its job named
// (checked_by) and ends the task landed, skipped (a repo contract that opts out) ends it checked, a conflict goes back
// to implement with the integrate result as its input, and unchecked (main moved, so the merged tree differs from the
// checked one) goes to the merged_check stage on the merged commit integrate recorded. A task pinned to v2 ends
// checked at its delivery.

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

const integrateSchema = contract.OutputContractFaroResultIntegrateV5

// implSummary is the summary of the walk's implement results: the integrate job's commit message carries it, never
// the tests' or the review's.
const implSummary = "Implemented the landing in one squash."

// conflictPaths is the typed evidence of a conflict.
var conflictPaths = []any{"core/task/apply.go", "db/migrations/0006_integrate.sql"}

// integrateMember builds one faro/result.integrate.v5 members[] entry.
func integrateMember(runID, taskID contract.UUID, seq int, status string, commit contract.GitSHA, paths []any, outRef, checkedBy any) map[string]any {
	var c any
	if commit != "" {
		c = string(commit)
	}
	if paths == nil {
		paths = []any{}
	}
	return map[string]any{
		"stage_run_id": string(runID),
		"task_id":      string(taskID),
		"task_seq":     seq,
		"status":       status,
		"commit":       c,
		"paths":        paths,
		"out_ref":      outRef,
		"checked_by":   checkedBy,
	}
}

// integrateBody is a faro/result.integrate.v5 body of status on main that reuses no check: commit and tip are the
// merged commit of unchecked and null otherwise, a conflict names conflictPaths. A landing is landedBody.
func integrateBody(status string, main contract.GitSHA, commit contract.GitSHA) map[string]any {
	paths := []any{}
	var c, tip, outRef any
	switch status {
	case "unchecked":
		if commit != "" {
			c, tip = string(commit), string(commit)
			outRef = "refs/faro/out/0193a1b2000070008000000000002329"
		}
	case "conflict":
		paths = conflictPaths
	}
	return map[string]any{
		"status":     status,
		"main":       string(main),
		"commit":     c,
		"tip":        tip,
		"attempts":   1,
		"paths":      paths,
		"checked_by": nil,
		"members":    []any{integrateMember(uuid7(nsRunRnd, 9001), uuid7(nsTask, 1), 7, status, commit, paths, outRef, nil)},
	}
}

// landedBody is a faro/result.integrate.v5 landing of commit on main reusing check run checkedBy.
func landedBody(main, commit contract.GitSHA, checkedBy contract.UUID) map[string]any {
	body := integrateBody("landed", main, "")
	body["commit"], body["tip"], body["checked_by"] = string(commit), string(commit), string(checkedBy)
	m := body["members"].([]any)[0].(map[string]any)
	m["commit"], m["checked_by"] = string(commit), string(checkedBy)
	return body
}

// passedCheck is the newest succeeded run of a check-kind stage that passed: the check an integrate job names.
func (d *devWorld) passedCheck() contract.UUID {
	d.t.Helper()
	for i := len(d.state.Runs) - 1; i >= 0; i-- {
		rec := d.state.Runs[i].Record
		if rec.Kind == contract.StageKindCheck && rec.State == contract.StageRunStateSucceeded && rec.RoutingKey != nil &&
			*rec.RoutingKey == contract.StageOutcomePassed {
			return rec.ID
		}
	}
	d.t.Fatal("no check run passed")
	return ""
}

// land ends integrate run integ, admitted, landed on main as commit, reusing the newest passed check.
func (d *devWorld) land(integ contract.UUID, main, commit contract.GitSHA) result {
	d.t.Helper()
	return d.finish(integ, integrateSchema, contract.StageOutcomeLanded, landedBody(main, commit, d.passedCheck()), nil)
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
	d.finish(review, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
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

// The shipped dev.repo (since v15, task 48775): integrate follows deliver, kind integrate with only the light capacity,
// holding the task's repo lease, its input the check or the merged check; merged_check is a check stage on the check
// capacity whose input is integrate; implement takes integrate's and merged_check's results as input. landed ends
// landed, skipped ends checked, unchecked goes to merged_check at most three times, then ends unchecked_exhausted; a
// passed merged check goes back to integrate and a failed one to implement once, then ends integrate_failed;
// implement's rerun runs the merged check again. No edge leaves integrate on failed: integrate runs no check.
func TestShippedDevRepoIntegratesAfterItsDelivery(t *testing.T) {
	var decl contract.WorkType
	if err := json.Unmarshal(shipped.WorkType(t, "dev.repo"), &decl); err != nil {
		t.Fatal(err)
	}
	if decl.Version < 15 {
		t.Fatalf("dev.repo version = %d, want at least 15 (v15's landing)", decl.Version)
	}
	stages := map[contract.Key]contract.WorkTypeStage{}
	for _, s := range decl.Stages {
		stages[s.ID] = s
	}
	integ := stages["integrate"]
	equal(t, "integrate kind", integ.Kind, contract.StageKindIntegrate)
	equal(t, "integrate capacity", integ.Capacity, contract.Key("light"))
	if l := integ.RepoLease; l == nil || l.From != "task_primary" || l.RepoID != nil {
		t.Fatalf("integrate repo lease %+v, want the task's primary repo", l)
	}
	if !slices.Equal(integ.InputFrom, []contract.Key{"check", "merged_check"}) {
		t.Fatalf("integrate input_from %v, want [check merged_check]", integ.InputFrom)
	}
	if integ.Integrate == nil || len(integ.Integrate.Params) != 0 || integ.Agent != nil || integ.Deliver != nil || integ.Check != nil {
		t.Fatalf("integrate stage %+v, want the integrate sub-object alone with no params", integ)
	}
	merged, ok := stages["merged_check"]
	if !ok || merged.Kind != contract.StageKindCheck || merged.Capacity != "check" || merged.RepoLease != nil ||
		!slices.Equal(merged.InputFrom, []contract.Key{"integrate"}) || merged.Check == nil || merged.Check.Image != "repo-toolchain" ||
		merged.Agent != nil || merged.Deliver != nil || merged.Integrate != nil {
		t.Fatalf("merged_check stage %+v (declared %v), want a check stage on the check capacity and the toolchain image, "+
			"no repo lease, its input integrate", merged, ok)
	}
	for _, from := range []contract.Key{"integrate", "merged_check"} {
		if !slices.Contains(stages["implement"].InputFrom, from) {
			t.Fatalf("implement input_from %v, want %s among them: its result is the evidence", stages["implement"].InputFrom, from)
		}
	}
	rerun := stages["implement"].Agent.Outcomes["rerun"]
	if rerun.OnlyAfter == nil || rerun.OnlyAfter.Stage != "merged_check" || rerun.OnlyAfter.Outcome != contract.StageOutcomeFailed {
		t.Fatalf("implement's rerun rule %+v, want it only after a failed merged check", rerun)
	}

	type route struct {
		stage, gate, end string
		bound            int
		exhaustedGate    string
		exhaustedEnd     string
	}
	edges := map[[2]string]route{}
	for _, e := range decl.Edges {
		r := route{stage: optional(e.To.Stage), gate: optional(e.To.Gate), end: optional(e.To.End)}
		if e.MaxTraversals != nil {
			r.bound = *e.MaxTraversals
		}
		if e.Exhausted != nil {
			r.exhaustedGate, r.exhaustedEnd = optional(e.Exhausted.Gate), optional(e.Exhausted.End)
		}
		edges[[2]string{string(e.From), string(e.On)}] = r
	}
	for on, want := range map[[2]string]route{
		{"deliver", "delivered"}:            {stage: "integrate"},
		{"deliver", "rejected"}:             {gate: "failure"},
		{"integrate", "landed"}:             {end: "landed"},
		{"integrate", "skipped"}:            {end: "checked"},
		{"integrate", "conflict"}:           {stage: "implement", bound: 2, exhaustedEnd: "conflict_exhausted"},
		{"integrate", "conflict_protected"}: {stage: "write_tests", bound: 2, exhaustedGate: "failure"},
		{"integrate", "unchecked"}:          {stage: "merged_check"},
		{"merged_check", "passed"}:          {stage: "integrate"},
		{"merged_check", "failed"}:          {stage: "implement", bound: 1, exhaustedEnd: "integrate_failed"},
		{"implement", "rerun"}:              {stage: "integrate"},
	} {
		if got, ok := edges[on]; !ok || got != want {
			t.Errorf("edge %s on %s = %+v (declared %v), want %+v", on[0], on[1], got, ok, want)
		}
	}
	if _, ok := edges[[2]string{"integrate", "failed"}]; ok {
		t.Error("an edge leaves integrate on failed: integrate runs no check, so it never fails one")
	}
	if slices.Contains(decl.TerminalOutcomes, "unchecked_exhausted") || !slices.Contains(decl.TerminalOutcomes, "integrate_failed") {
		t.Fatalf("terminal outcomes %v, want integrate_failed and no unchecked_exhausted", decl.TerminalOutcomes)
	}
	// The declaration loads with every shipped result schema it names.
	newDevWorldV9(t)
}

func optional[T ~string](v *T) string {
	if v == nil {
		return ""
	}
	return string(*v)
}

// After the delivery the task runs integrate, admitted only holding the task's repo lease, on the light capacity; its
// job lands the commit the newest check passed (from_run that check), diffed from the task's oldest base, with no check
// of its own, Faro's author, a message of the task title, implement's summary and the task's seq, and the delivered
// branch to delete with the commit it was delivered at.
func TestIntegrateJobLandsTheCheckedCommitHoldingTheRepoLease(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, check, integ := toIntegrate(t, d)
	rec := d.run(integ)
	equal(t, "integrate run kind", rec.Kind, contract.StageKindIntegrate)
	d.advance(time.Second)
	d.reject(d.admitted(integ, false), contract.RejectReasonInvalidTransition)

	job := d.admit(integ)
	equal(t, "kind", job.Kind, contract.StageKindIntegrate)
	equal(t, "workspace", job.WorkspaceKind, contract.WorkspaceKindRwMain)
	equal(t, "interruptible", job.Interruptible, false)
	equal(t, "capacity", job.Capacity.Key, contract.Key("light"))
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
	task := d.task()
	want := task.Spec.Title + "\n\n" + implSummary + "\n\nfaro task #" + strconv.FormatInt(int64(task.Seq), 10)
	if len(spec.Integrate.Members) != 1 {
		t.Fatalf("integrate members %+v, want 1 member", spec.Integrate.Members)
	}
	member := spec.Integrate.Members[0]
	equal(t, "member run id", member.StageRunID, integ)
	equal(t, "member commit", member.Commit, sha("2"))
	equal(t, "member checked commit", member.CheckedCommit, sha("2"))
	equal(t, "member checked by", member.CheckedBy, check)
	equal(t, "commit message", member.Message, want)
	if b := member.TaskBranch; b == nil || *b != "faro/7-fixture-change" {
		t.Fatalf("task branch %v, want the delivered ref faro/7-fixture-change", b)
	}
	if c := member.TaskBranchCommit; c == nil || *c != sha("2") {
		t.Fatalf("task branch commit %v, want the delivered commit %s", c, sha("2"))
	}
	if spec.Integrate.OptedOut != nil && *spec.Integrate.OptedOut {
		t.Fatal("core filled opted_out: only Prepare reads the repo contract")
	}
	if job.Dev == nil || job.Dev.Harvest.Author != *d.env.Config.Git.Author {
		t.Fatalf("job dev %+v, want Faro's commit author", job.Dev)
	}
}

// A landing that reuses the check its job named ends the task landed after six runs, one of each stage, keeping
// that check run as checked_by.
func TestALandingEndsTheTaskLanded(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, check, integ := toIntegrate(t, d)
	d.admit(integ)
	d.land(integ, sha("e"), sha("f"))
	d.mustTask(contract.TaskStateDone)
	if rec := d.run(integ); rec.Result == nil || (*rec.Result)["checked_by"] != string(check) {
		t.Fatalf("stored landing %v, want checked_by the check run %s", rec.Result, check)
	}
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
	d := newDevWorldV8(t)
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
	d := newDevWorldV8(t)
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
	d.finish(review, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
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

// An integrate run whose result is not a fitting faro/result.integrate.v4 is unfit: failed(invalid_output), no result
// kept, no merged check and nothing landed. A landing must name the passed check its job named as checked_by (the
// guarantee that the landed tree passed a check), and an unchecked result its merged commit, recorded as its output.
func TestAnUnfitIntegrateResultFailsInvalidOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema contract.OutputContract
		key    contract.StageOutcome
		body   func(d *devWorld, integ contract.UUID) map[string]any
		out    bool
	}{
		{"a check verdict", checkSchema, contract.StageOutcomePassed,
			func(*devWorld, contract.UUID) map[string]any { return checkBody("passed", sha("2")) }, false},
		{"a v3 result failed by its own check", "faro/result.integrate.v3", contract.StageOutcomeFailed,
			func(*devWorld, contract.UUID) map[string]any {
				b := integrateBody("unchecked", sha("e"), sha("c"))
				b["status"] = "failed"
				return b
			}, false},
		{"a conflict naming no path", integrateSchema, contract.StageOutcomeConflict, func(*devWorld, contract.UUID) map[string]any {
			b := integrateBody("conflict", sha("e"), "")
			b["paths"] = []any{}
			return b
		}, false},
		{"a status its routing key disagrees with", integrateSchema, contract.StageOutcomeLanded,
			func(*devWorld, contract.UUID) map[string]any { return integrateBody("skipped", sha("e"), "") }, false},
		{"a landing naming no check", integrateSchema, contract.StageOutcomeLanded,
			func(*devWorld, contract.UUID) map[string]any {
				b := integrateBody("landed", sha("e"), "")
				b["commit"], b["tip"] = string(sha("f")), string(sha("f"))
				return b
			}, false},
		{"a landing naming a run that is not its job's check", integrateSchema, contract.StageOutcomeLanded,
			func(d *devWorld, integ contract.UUID) map[string]any { return landedBody(sha("e"), sha("f"), integ) }, false},
		{"a landing naming no commit", integrateSchema, contract.StageOutcomeLanded,
			func(d *devWorld, _ contract.UUID) map[string]any {
				b := landedBody(sha("e"), sha("f"), d.passedCheck())
				b["commit"] = nil
				return b
			}, false},
		{"unchecked naming no merged commit", integrateSchema, "unchecked",
			func(*devWorld, contract.UUID) map[string]any { return integrateBody("unchecked", sha("e"), "") }, true},
		{"unchecked recording no output", integrateSchema, "unchecked",
			func(*devWorld, contract.UUID) map[string]any { return integrateBody("unchecked", sha("e"), sha("c")) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorldV8(t)
			_, _, _, integ := toIntegrate(t, d)
			d.admit(integ)
			var out *contract.StageOutput
			if tc.out {
				out = output(integ, sha("e"), sha("c"))
			}
			d.finish(integ, tc.schema, tc.key, tc.body(d, integ), out)
			wantInvalidOutput(t, d, integ)
			for _, r := range d.state.Runs {
				if r.Record.Stage == "merged_check" {
					t.Fatalf("an unfit integrate result created merged check run %s", r.Record.ID)
				}
			}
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
