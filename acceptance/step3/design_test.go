package step3_test

// dev.repo v13 through the pure core (task 17744): an M or L task enters at design, a read-only architect run on the
// main branch, and the design's note reaches every later agent job as inputs.context; an S task enters at write_tests
// and runs as before. A blocked design asks its decision gate; a review's redesign returns to design once, a second one
// opening a failure gate, while its changes go to implement as before.

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// designSchema is the architect's result schema.
const designSchema = contract.OutputContract("faro/result.design.v1")

// designNote and redesignNote are the notes of a first and a second design.
const (
	designNote   = "# Design\n\nPort: core/graph owns EntryFor; the declaration's entry_by_tier is the only rule.\n"
	redesignNote = "# Design, second round\n\nThe tier rule stays data; core reads the pinned declaration alone.\n"
)

// designBody is a faro/result.design.v1 body of status: note on done, the question on blocked.
func designBody(status, note string) map[string]any {
	body := map[string]any{"status": status, "summary": "Designed the change.", "design_md": nil, "question": nil,
		"found": []any{}}
	switch status {
	case "done":
		body["design_md"] = note
	case "blocked":
		body["question"] = question()
	}
	return body
}

// submitTier submits a task of tier on hostres and claims entry, the stage its tier enters at, after a claim of
// other, a stage it does not enter at, is refused; it returns entry's first run.
func (d *devWorld) submitTier(tier contract.Tier, entry, other contract.Key) contract.UUID {
	d.t.Helper()
	in := d.submitted()
	p := in.Payload.(contract.EventPayloadTaskSubmitted)
	p.WorkType, p.Spec.WorkType = d.ref, d.ref.Name
	p.Spec.Repos = []contract.TaskRepo{{RepoID: "hostres", Kind: contract.RepoKindPrimary}}
	p.Spec.Tier = tier
	in.Payload = p
	d.accept(in)
	d.advance(time.Second)
	d.reject(d.claimed(other), contract.RejectReasonInvalidTransition)
	d.accept(d.claimed(entry))
	if got := d.run(d.last()).Stage; got != entry {
		d.t.Fatalf("a tier %s task's first run is at %s, want %s", tier, got, entry)
	}
	return d.last()
}

// wantDesignJob requires job to be the architect's read-only run on the main pin writing faro/result.design.v1.
func wantDesignJob(t *testing.T, job contract.Job) {
	t.Helper()
	a := job.Spec.Agent
	if job.WorkspaceKind != contract.WorkspaceKindRoMain || len(job.Repos) != 1 || job.Repos[0].Checkout != nil ||
		a == nil || a.Role != "architect" || a.Result.ID != designSchema || len(a.Permissions) != 1 ||
		a.Permissions[0] != contract.PermissionRo {
		t.Fatalf("design job workspace %s repos %+v agent %+v, want the architect read-only on the main pin writing %s",
			job.WorkspaceKind, job.Repos, a, designSchema)
	}
}

// wantContext requires job's inputs.context to be exactly the stored result of design run designRun ended done with
// note.
func wantContext(t *testing.T, what string, job contract.Job, designRun contract.UUID, note string) {
	t.Helper()
	got := job.Spec.Agent.Inputs.Context
	want := []contract.StageResult{{Stage: "design", StageRunID: designRun, Schema: designSchema,
		RoutingKey: contract.StageOutcomeDone, Body: contract.StageResultBody(designBody("done", note))}}
	sameJSON(t, what+" inputs context", got, want)
}

// wantNoContext requires job to carry no inputs.context.
func wantNoContext(t *testing.T, what string, job contract.Job) {
	t.Helper()
	if got := job.Spec.Agent.Inputs.Context; len(got) != 0 {
		t.Fatalf("%s inputs context %+v, want none", what, got)
	}
}

// designToReview drives a task of tier through design (done with designNote), tests (b → 1), code (1 → 2) and a passing
// check to its review run, requiring the note in the tests', implement's and review's jobs beside each one's own
// stage input.
func designToReview(t *testing.T, d *devWorld, tier contract.Tier) (design, impl, review contract.UUID, reviewJob contract.Job) {
	t.Helper()
	design = d.submitTier(tier, "design", "write_tests")
	first := d.admit(design)
	wantDesignJob(t, first)
	wantNoContext(t, "first design", first)
	if got := first.Spec.Agent.Inputs.StageResult; got != nil {
		t.Fatalf("first design stage input %+v, want none: it designs from the brief and main", got)
	}
	d.finish(design, designSchema, contract.StageOutcomeDone, designBody("done", designNote), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("a done design opened gate %+v, want write_tests next: the owner approves no design", *g)
	}

	tests := d.next(design, "write_tests")
	job := d.admit(tests)
	wantContext(t, "write_tests", job, design, designNote)
	if job.Repos[0].Checkout != nil || job.Spec.Agent.Inputs.StageResult != nil {
		t.Fatalf("write_tests checkout %+v stage input %+v, want the main pin and no stage input: the note is context",
			job.Repos[0].Checkout, job.Spec.Agent.Inputs.StageResult)
	}
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))

	impl = d.next(tests, "implement")
	job = d.admit(impl)
	wantContext(t, "implement", job, design, designNote)
	stageResultFrom(t, job, tests, "write_tests", contract.StageOutcomeDone)
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)

	review = d.next(check, "review")
	reviewJob = d.admit(review)
	wantContext(t, "review", reviewJob, design, designNote)
	stageResultFrom(t, reviewJob, impl, "implement", contract.StageOutcomeDone)
	wantCheckout(t, reviewJob, sha("2"), impl)
	return design, impl, review, reviewJob
}

// approveAndLand approves review, an admitted run, delivers commit and lands it, ending the task landed.
func approveAndLand(t *testing.T, d *devWorld, review contract.UUID, commit contract.GitSHA) {
	t.Helper()
	d.finish(review, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(commit), nil)
	integ := d.next(deliver, "integrate")
	d.admit(integ)
	d.finish(integ, integrateSchema, contract.StageOutcomeLanded, integrateBody("landed", sha("e"), sha("f")), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
}

// AC-1: an M or L task runs design first, and the note it ends done with is an input of the write_tests, implement
// and review jobs that follow; the task then lands as before.
func TestDevRepoMAndLTasksDesignFirstAndHandTheNoteToTestsImplementAndReview(t *testing.T) {
	for _, tier := range []contract.Tier{contract.TierM, contract.TierL} {
		t.Run(string(tier), func(t *testing.T) {
			d := newDevWorldV9(t)
			_, _, review, _ := designToReview(t, d, tier)
			approveAndLand(t, d, review, sha("2"))
		})
	}
}

// AC-2: an S task enters at write_tests (a claim at design is refused), never runs design and carries no context in
// any job: it walks tests, implement, check, review and delivery exactly as before v13.
func TestDevRepoSTaskSkipsDesignAndRunsAsBefore(t *testing.T) {
	d := newDevWorldV9(t)
	tests := d.submitTier(contract.TierS, "write_tests", "design")
	job := d.admit(tests)
	wantNoContext(t, "write_tests", job)
	if job.WorkspaceKind != contract.WorkspaceKindRwMain || job.Repos[0].Checkout != nil || !writesProtected(job) {
		t.Fatalf("write_tests job workspace %s checkout %+v dev %+v, want rw-main on the main pin writing protected paths",
			job.WorkspaceKind, job.Repos[0].Checkout, job.Dev)
	}
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	job = d.admit(impl)
	wantNoContext(t, "implement", job)
	stageResultFrom(t, job, tests, "write_tests", contract.StageOutcomeDone)
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	review := d.next(check, "review")
	job = d.admit(review)
	wantNoContext(t, "review", job)
	approveAndLand(t, d, review, sha("2"))
	for _, r := range d.state.Runs {
		if r.Record.Stage == "design" {
			t.Fatalf("an S task ran design (run %s)\nhistory:\n%s", r.Record.ID, strings.Join(d.log, "\n"))
		}
	}
}

// A task pinned to dev.repo v11, as released, keeps that version's graph whatever its tier: an M task enters at
// write_tests, since v11 has no design stage.
func TestDevRepoV11PinnedMTaskEntersAtWriteTests(t *testing.T) {
	d := newDevWorldOf(t, "dev.repo", shipped.Released(t, "dev.repo", 11))
	if d.ref.Version != 11 {
		t.Fatalf("the released declaration is dev.repo v%d, want v11", d.ref.Version)
	}
	tests := d.submitTier(contract.TierM, "write_tests", "design")
	wantNoContext(t, "v11 write_tests", d.admit(tests))
}

// AC-1: a design ending blocked opens the usual decision gate on its run, asking its question; the answer queues
// design again, whose job carries the answer, and its done goes on to write_tests.
func TestDevRepoBlockedDesignOpensTheDecisionGate(t *testing.T) {
	d := newDevWorldV9(t)
	design := d.submitTier(contract.TierM, "design", "write_tests")
	d.admit(design)
	d.finish(design, designSchema, contract.StageOutcomeBlocked, designBody("blocked", ""), nil)
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindDecision || g.StageRunID == nil || *g.StageRunID != design ||
		g.Context.Source != contract.ContextSourceAgentBlocked || g.Question != "Which repo is meant?" {
		t.Fatalf("open gate %+v, want the design's decision gate asking its question", g)
	}
	d.mustTask(contract.TaskStateBlocked)

	d.advance(time.Minute)
	d.accept(d.answered(g.ID, "ours", reviewer))
	d.mustTask(contract.TaskStateQueued)
	d.advance(time.Second)
	d.accept(d.claimed("design"))
	again := d.next(design, "design")
	job := d.admit(again)
	wantDesignJob(t, job)
	if a := job.Spec.Agent.Inputs.GateAnswer; a == nil || a.Option != "ours" {
		t.Fatalf("resumed design gate answer %+v, want ours", a)
	}
	d.finish(again, designSchema, contract.StageOutcomeDone, designBody("done", designNote), nil)
	wantContext(t, "write_tests after the answered design", d.admit(d.next(again, "write_tests")), again, designNote)
}

// A review's changes go back to implement, never to design: the implement job keeps the first note as context.
func TestDevRepoReviewChangesDoNotRerunDesign(t *testing.T) {
	d := newDevWorldV9(t)
	design, _, review, _ := designToReview(t, d, contract.TierM)
	d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("core/task/apply.go", 12, "blocking", "Rename it.")), nil)
	fix := d.next(review, "implement")
	job := d.admit(fix)
	wantContext(t, "implement after changes", job, design, designNote)
	stageResultFrom(t, job, review, "review", "changes")
}

// AC-1: a review whose finding holds the design note itself wrong ends redesign: design runs once more, reading the
// review's findings as its stage input and its own earlier note as context, still on the main pin; its new note then
// reaches the tests, implement and the next review. A second redesign opens a failure gate on that review run instead
// of a third design.
func TestDevRepoReviewRedesignReturnsToDesignOnceThenOpensAFailureGate(t *testing.T) {
	d := newDevWorldV9(t)
	design, _, review, _ := designToReview(t, d, contract.TierM)
	wrong := reviewBody("redesign", finding("core/task/apply.go", 172, "blocking",
		"The note routes tiers with a branch in core; the declaration must own the rule."))
	r := d.finish(review, reviewSchemaOf(d), "redesign", wrong, nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("the first redesign opened gate %+v, want design again\n%s", *g, describe(r.in, r.out))
	}
	again := d.next(review, "design")
	job := d.admit(again)
	wantDesignJob(t, job)
	stageResultFrom(t, job, review, "review", "redesign")
	wantContext(t, "redesign", job, design, designNote)
	d.finish(again, designSchema, contract.StageOutcomeDone, designBody("done", redesignNote), nil)

	tests := d.next(again, "write_tests")
	job = d.admit(tests)
	wantContext(t, "write_tests after the redesign", job, again, redesignNote)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("2"), sha("3")))
	impl := d.next(tests, "implement")
	wantContext(t, "implement after the redesign", d.admit(impl), again, redesignNote)
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("3"), sha("4")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("4")), nil)
	second := d.next(check, "review")
	wantContext(t, "review after the redesign", d.admit(second), again, redesignNote)

	r = d.finish(second, reviewSchemaOf(d), "redesign", wrong, nil)
	edgeBoundGate(t, d.world, second)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the second redesign created %d runs, want none: the bound opens a gate", len(created))
	}
}
