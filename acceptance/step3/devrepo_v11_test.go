package step3_test

// dev.repo v11 through the pure core (task 9877; live task 9767: after a red merged check from a load timeout the
// implementer opened a decision gate to ask whether it might run make check to completion). rerun and recheck need
// only the failing tests and why the failure is not the change's: faro's own check and integrate stages run the
// repository's full check again on the unchanged tree, so the implement run proves nothing with a full run of its own.
// A rerun or recheck whose evidence holds no passing run is accepted on its edge with no gate.

import (
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// implV6Schema is dev.repo v11's implement schema: result.implement.v5 whose rerun and recheck text asks for the
// failing tests and why, never a full run.
const implV6Schema = contract.OutputContract("faro/result.implement.v6")

// loadTimeout is the failed check's lines of a load timeout in a test the change leaves alone.
const loadTimeout = "--- FAIL: TestDaemonServesUnderLoad (600.00s)\npanic: test timed out after 10m0s\n" +
	"FAIL\tgithub.com/Shiftuia/faro/acceptance/step10\t600.012s"

// notTheChange is why the failure is not the change's: the timeout's lines and the change's paths.
const notTheChange = "A load timeout, not an assertion, while the host ran two checks. The change touches " +
	"config/work-types/dev.repo.json alone; acceptance/step10 and what it drives are untouched."

// failingTestBody is a v11 implement body of status rerun or recheck whose evidence is the failing test and why it is
// not the change's, with nothing re-run.
func failingTestBody(status string) map[string]any {
	body := v9Body(status)
	switch status {
	case "rerun":
		body["rerun"] = map[string]any{"failed": loadTimeout,
			"reran": "Nothing: integrate runs the repository's full check again.", "results": notTheChange}
	case "recheck":
		body["recheck"] = map[string]any{"tests": []any{"./acceptance/step10 TestDaemonServesUnderLoad"},
			"evidence": loadTimeout + "\n" + notTheChange}
	}
	return body
}

// wantAcceptedNoChange requires run, ended on key with no output, succeeded with its evidence kept in its result and
// opened no gate.
func wantAcceptedNoChange(t *testing.T, d *devWorld, r result, run contract.UUID, key string, evidence any) {
	t.Helper()
	if g := d.openGate(); g != nil {
		t.Fatalf("the %s opened gate %+v, want its edge followed\n%s", key, *g, describe(r.in, r.out))
	}
	rec := d.run(run)
	if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || string(*rec.RoutingKey) != key ||
		rec.Output != nil || rec.Result == nil {
		t.Fatalf("%s run %s(%v) key %v output %v, want succeeded on %s with no output\n%s", key, rec.State,
			rec.FailureClass, rec.RoutingKey, rec.Output, key, describe(r.in, r.out))
	}
	sameJSON(t, "the "+key+"'s evidence in its result", (*rec.Result)[key], evidence)
}

// After a red merged check, a rerun naming the timed-out test and why it is not the change's, having re-run nothing,
// re-enters integrate (v19), whose unchecked merged commit runs the merged check again; its pass lands that commit,
// and the task ends landed.
func TestDevRepoV11RerunWithFailingTestEvidenceAndNoFullRunIsAccepted(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	_, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
	if rule := d.admitRule(impl, "rerun"); !rule.Allowed || rule.TreePolicy == nil ||
		*rule.TreePolicy != contract.TreePolicyUnchanged {
		t.Fatalf("implement job rule for rerun after a red merged check %+v, want allowed on an unchanged tree", rule)
	}
	body := failingTestBody("rerun")
	r := d.finish(impl, implV6Schema, "rerun", body, nil)
	wantAcceptedNoChange(t, d, r, impl, "rerun", body["rerun"])

	requeue := d.next(impl, "integrate")
	d.admit(requeue)
	recheck := d.unchecked(requeue, sha("e"), sha("c"))
	d.mergedCheckJob(recheck, requeue, sha("c"))
	d.finish(recheck, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("c")), nil)
	again := d.next(recheck, "integrate")
	d.wantIntegrateJob(again, recheck, sha("c"), sha("e"))
	d.land(again, sha("e"), sha("f"))
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
}

// After a failed check, a recheck naming the timed-out test and why it is not the change's, having re-run nothing,
// runs the check again on the same tree; its pass goes on to the review.
func TestDevRepoV11RecheckWithFailingTestEvidenceAndNoFullRunIsAccepted(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	check := v9Implement(t, d, impl, sha("1"), sha("2"))
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)
	flaky := d.next(check, "implement")
	if rule := d.admitRule(flaky, "recheck"); !rule.Allowed || rule.TreePolicy == nil ||
		*rule.TreePolicy != contract.TreePolicyUnchanged {
		t.Fatalf("implement job rule for recheck after a failed check %+v, want allowed on an unchanged tree", rule)
	}
	body := failingTestBody("recheck")
	r := d.finish(flaky, implV6Schema, "recheck", body, nil)
	wantAcceptedNoChange(t, d, r, flaky, "recheck", body["recheck"])

	again := d.next(flaky, "check")
	wantCheckout(t, d.admit(again), sha("2"), impl)
	d.finish(again, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	d.next(again, "review")
}

// A task pinned to dev.repo v10 as released keeps writing faro/result.implement.v5 after v11 ships: its recheck
// after a failed check still runs the check again.
func TestDevRepoV10PinnedTaskKeepsResultImplementV5(t *testing.T) {
	d := newDevWorldOf(t, "dev.repo", shipped.Released(t, "dev.repo", 10))
	if d.ref.Version != 10 || implSchemaOf(d) != "faro/result.implement.v5" {
		t.Fatalf("the released declaration is dev.repo v%d writing %s, want v10 on faro/result.implement.v5",
			d.ref.Version, implSchemaOf(d))
	}
	_, impl := v9Tests(t, d)
	check := v9Implement(t, d, impl, sha("1"), sha("2"))
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)
	flaky := d.next(check, "implement")
	d.admit(flaky)
	d.finish(flaky, "faro/result.implement.v5", "recheck", v9Body("recheck"), nil)
	wantCheckout(t, d.admit(d.next(flaky, "check")), sha("2"), impl)
}
