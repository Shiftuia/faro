package step6_test

// dev.repo v9 through the writer (task 8794): a task that lands after its implementer answered a failed check with
// recheck files one backlog task per test the recheck named, "flaky: <test>", in the landing's transaction, so the
// flake is fixed later instead of stopping this task. And over-long agent text faro copies into a capped field of its
// own is clipped, not refused: a found item's brief past 4000 characters is filed cut with a marker naming the run
// whose stored result keeps the whole text.

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// flaky is the test v9's recheck names, and flakyEvidence its evidence.
const (
	flaky         = "./acceptance/step4 TestLeaseReclaim"
	flakyEvidence = "--- FAIL: TestLeaseReclaim (229.01s) under host load; go test -count=5 ./acceptance/step4/ passes 5 of 5."
)

// implementV9 is a faro/result.implement.v6 result (the shipped v11's, v12's and v13's) of key: done recording commit,
// or recheck naming flaky with no output.
func implementV9(key, commit string) func(contract.UUID) object {
	return func(run contract.UUID) object {
		members := object{"test_wrong": nil, "rerun": nil, "recheck": nil, "found": list()}
		if key == "recheck" {
			members["recheck"] = object{"tests": []string{flaky}, "evidence": flakyEvidence}
			return devResult("faro/result.implement.v6", key, members, nil)
		}
		return devResult("faro/result.implement.v6", key, members, outputOf(run, commitOf("tests"), commit))
	}
}

// delivered is a local-branch delivery of commit.
func delivered(commit string) func(contract.UUID) object {
	return func(contract.UUID) object {
		return object{"schema": "faro/delivery.v2", "routing_key": "delivered", "body": object{"target": "local-branch",
			"status": "delivered", "ref": "faro/7-fixture-change", "commit": commit, "recovered": false, "rejection": nil,
			"detail": nil}, "tree_sha": nil}
	}
}

// landed is integrate's landing of the checked change on main.
func landed(commit string) func(contract.UUID) object {
	return func(contract.UUID) object {
		return object{"schema": "faro/result.integrate.v3", "routing_key": "landed", "body": object{"status": "landed",
			"main": commitOf("main"), "commit": commit, "attempts": 1, "paths": []object{}, "archived": []object{},
			"check": object{"image": "localhost/faro-toolchain@sha256:" + strings.Repeat("7", 64), "argv": []string{"make", "check"},
				"exit_code": 0, "signal": nil, "timed_out": false, "output_bytes": 3, "truncated": false, "log_tail": "ok\n",
				"fail_lines": []object{}}},
			"tree_sha": nil}
	}
}

// newV9Flow is a devFlow on the shipped dev.repo, which must be v13 (v9's rules, the protected handoff, an S task
// skipping design), with its terminal outcomes registered as a database that applied it holds them.
func newV9Flow(t *testing.T) *devFlow {
	t.Helper()
	d := newDevFlow(t, shipped.AllWorkTypes(t), "dev.repo")
	if v := scalar[int](t, d.f.peer, `SELECT w.version FROM tasks t JOIN work_types w ON w.sha256=t.work_type_sha256
		WHERE t.id=?`, d.task); v != 13 {
		t.Fatalf("the task pins dev.repo v%d, want the shipped v13 (v9's rules, a conflict bounded twice, implement on result.implement.v6, the protected handoff, review on result.review.v3)", v)
	}
	for _, code := range []string{"checked", "landed", "failed", "review_exhausted", "check_exhausted", "test_return_exhausted",
		"conflict_exhausted", "integrate_failed"} {
		write(t, d.f.db, `INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'declaration', 1)
			ON CONFLICT DO NOTHING`, code)
	}
	return d
}

// A v9 task whose implementer answered a failed check with recheck, and whose check then passed, files one backlog
// task per flaky test when it lands: titled "flaky: <test>", a defect at tier S in the parent's repo, its brief holding
// the recheck's evidence, filed in the transaction of the integrate run's end. Nothing is filed before the landing.
func TestATaskThatLandsAfterARecheckFilesItsFlakyTest(t *testing.T) {
	d := newV9Flow(t)
	d.finish("write_tests", testsDone())
	impl := commitOf("impl")
	d.finish("implement", implementV9("done", impl))
	d.finish("check", checkDone(t, "failed", impl))
	recheck, _ := d.finish("implement", implementV9("recheck", ""))
	if got := d.runState(recheck); got != "succeeded/-" {
		t.Fatalf("recheck run %s, want succeeded", got)
	}
	d.finish("check", checkDone(t, "passed", impl))
	d.finish("review", reviewDoneAs("faro/result.review.v3", "approve", nil))
	d.finish("deliver", delivered(impl))
	if got := d.filed(); len(got) != 0 {
		t.Fatalf("filed %+v before the landing, want nothing yet", got)
	}
	_, end := d.finish("integrate", landed(commitOf("landed")))
	want(t, scalar[string](t, d.f.peer, "SELECT state||'/'||COALESCE(outcome_code,'-') FROM tasks WHERE id=?", d.task), "done/landed")
	filed := d.filed()
	if len(filed) != 1 {
		t.Fatalf("filed %+v, want the one flaky test", filed)
	}
	d.wantFiled(byTitle(t, filed, "flaky: "+flaky), "S", "hostres", labelsOf(d.seq, "defect"), end, flaky, flakyEvidence)
}

// A found item's brief past 4000 characters is filed, not dropped: its first part kept, the rest cut with a marker
// naming the run whose stored result keeps the whole brief, the filed brief within 4000 characters plus that marker
// and faro's own trailer. A brief of exactly 4000 characters is filed whole.
func TestAnOverLongFoundBriefIsClippedNotDropped(t *testing.T) {
	const head = 3000
	long := strings.Repeat("a", head) + strings.Repeat("b", 2995) + "TAIL."
	exact := strings.Repeat("c", 3995) + "TAIL."
	d := newDevFlow(t, shipped.AllWorkTypes(t), "dev.repo")
	tests, _ := d.finish("write_tests", testsDone(item("hostres: a long finding", long, "M", "defect", "hostres"),
		item("hostres: a finding at the bound", exact, "S", "debt", "hostres")))
	if got := d.runState(tests); got != "succeeded/-" {
		t.Fatalf("write_tests run %s, want succeeded: an over-long brief is faro's to clip", got)
	}
	filed := d.filed()
	if len(filed) != 2 {
		t.Fatalf("filed %+v, want both items", filed)
	}
	clipped := byTitle(t, filed, "hostres: a long finding")
	if !strings.HasPrefix(clipped.brief, long[:head]) {
		t.Errorf("clipped brief %.80q..., want it to begin with the item's first %d characters", clipped.brief, head)
	}
	if strings.Contains(clipped.brief, "TAIL.") {
		t.Error("clipped brief keeps the item's end, want it cut")
	}
	if !strings.Contains(clipped.brief, string(tests)) {
		t.Errorf("clipped brief ...%q does not name run %s, whose result keeps the whole text",
			clipped.brief[max(0, len(clipped.brief)-300):], tests)
	}
	if n := utf8.RuneCountInString(clipped.brief); n > 5000 {
		t.Errorf("clipped brief is %d characters, want 4000 and the marker and trailer", n)
	}
	stored := scalar[string](t, d.f.peer, "SELECT result_json FROM stage_runs WHERE id=?", tests)
	if !strings.Contains(stored, long) {
		t.Error("the run's stored result lost the whole brief")
	}
	whole := byTitle(t, filed, "hostres: a finding at the bound")
	if !strings.Contains(whole.brief, exact) {
		t.Errorf("a brief of exactly 4000 characters was cut: %.80q...", whole.brief)
	}
}
