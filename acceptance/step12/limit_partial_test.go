package step12_test

// Task 58970: a run stopped at its route's limit with a changed tree ends failed(limit) carrying the partial commit
// the worker harvested. The writer stores it on the run as partial_output, apart from output; the read API serves it
// on the task's detail and on the run, and the task page names it on the run's history row.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
)

// partialCommit and partialBase are the commit a limited run's harvest built and the stage's base it was cut from.
const (
	partialCommit = "5e1f0c2d3a4b5c6d7e8f90a1b2c3d4e5f6a7b8c9"
	partialBase   = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"
)

// partialOf is the partial_output a limit end of run carries: its own out ref holding partialCommit.
func partialOf(run contract.UUID) object {
	return object{"repo_id": "hostres", "base": partialBase, "commit": partialCommit,
		"ref": "refs/faro/out/" + strings.ReplaceAll(string(run), "-", "")}
}

// runOf is the stage run id of the task detail's stage_runs.
func runOf(t *testing.T, detail object, run contract.UUID) object {
	t.Helper()
	for _, r := range list(t, detail["stage_runs"]) {
		if r.(object)["id"] == string(run) {
			return r.(object)
		}
	}
	t.Fatalf("the task detail has no stage run %s", run)
	return nil
}

// A limit end carrying a partial records it on the run, the run's output stays empty, and the stage moves on to the
// next account at once as any limit does; the read API serves the partial on the task's detail and on the run itself.
func TestLimitEndStoresItsPartialApartFromTheOutput(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "limit-partial")
	must(t, e.Schedule(t.Context()))
	run1, cmd1, session1 := claimedJob(t, f, task)
	now = instant(minute)
	endRun(t, f, e, task, run1, cmd1, session1, object{"resets_at": nil, "partial_output": partialOf(run1)})

	want(t, scalar[string](t, f.peer, "SELECT failure_class FROM stage_runs WHERE id=?", run1), "limit")
	if _, state, route, _ := attempt(t, f, task, 2); route != "codex/codex-b" || state != "starting" {
		t.Fatalf("attempt 2 %s routed %q, want the next account starting now", state, route)
	}
	detail := read(t, f.reads(at(minute)), "/v1/tasks/"+string(task), schemaTask)
	limited := runOf(t, detail, run1)
	if got := limited["partial_output"]; !jsonSame(t, got, partialOf(run1)) {
		t.Fatalf("the limited run's partial_output %v, want %v", got, partialOf(run1))
	}
	if out, ok := limited["output"]; ok && out != nil {
		t.Fatalf("the limited run recorded output %v, want none: a partial is never the stage's output", out)
	}
	alone := read(t, f.reads(at(minute)), "/v1/stage-runs/"+string(run1), schemaStageRun)
	if !jsonSame(t, alone["partial_output"], partialOf(run1)) {
		t.Fatalf("GET /v1/stage-runs/%s partial_output %v, want %v", run1, alone["partial_output"], partialOf(run1))
	}
	if next := runOf(t, detail, attemptID(t, f, task, 2)); next["partial_output"] != nil {
		t.Fatalf("attempt 2 carries partial_output %v before it ended", next["partial_output"])
	}
}

// A limit end without a partial (its tree was unchanged, or the harvest refused it) records none, and the read
// serves none.
func TestLimitEndWithoutAPartialRecordsNone(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "limit-no-partial")
	must(t, e.Schedule(t.Context()))
	run1, cmd1, session1 := claimedJob(t, f, task)
	now = instant(minute)
	endRun(t, f, e, task, run1, cmd1, session1, object{"resets_at": nil})

	limited := runOf(t, read(t, f.reads(at(minute)), "/v1/tasks/"+string(task), schemaTask), run1)
	if p, ok := limited["partial_output"]; ok && p != nil {
		t.Fatalf("a limit end without a partial reads partial_output %v, want none", p)
	}
}

// The task page's history names a run's partial on its row, beside its failure class: the commit's short form in
// the row, the whole commit and its ref in a title.
func TestUITaskHistoryNamesALimitedRunsPartial(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "limit-partial-ui")
	must(t, e.Schedule(t.Context()))
	run1, cmd1, session1 := claimedJob(t, f, task)
	now = instant(minute)
	endRun(t, f, e, task, run1, cmd1, session1, object{"resets_at": nil, "partial_output": partialOf(run1)})

	rows := historyRows(t, page(t, f.screen(at(minute)), "/ui/tasks/"+string(task), http.StatusOK))
	if len(rows) < 2 {
		t.Fatalf("%d history rows, want the limited run and its successor", len(rows))
	}
	shows(t, visible(rows[0]), "limit", "partial "+partialCommit[:7])
	ref := partialOf(run1)["ref"].(string)
	if !slices.ContainsFunc(titles(rows[0]), func(title string) bool {
		return strings.Contains(title, partialCommit) && strings.Contains(title, ref)
	}) {
		t.Errorf("no title on the limited run's row names %s and %s: %q", partialCommit, ref, titles(rows[0]))
	}
	if strings.Contains(visible(rows[1]), "partial") {
		t.Errorf("the successor's row names a partial it does not hold: %s", visible(rows[1]))
	}
}

// attemptID is the id of the task's execute run at attempt n.
func attemptID(t *testing.T, f *fixture, task contract.UUID, n int) contract.UUID {
	t.Helper()
	run, _, _, _ := attempt(t, f, task, n)
	return run
}

// jsonSame reports whether got, a decoded JSON value, holds exactly the members of wantObj.
func jsonSame(t *testing.T, got any, wantObj object) bool {
	t.Helper()
	obj, ok := got.(object)
	if !ok || len(obj) != len(wantObj) {
		return false
	}
	for k, v := range wantObj {
		if obj[k] != v {
			return false
		}
	}
	return true
}
