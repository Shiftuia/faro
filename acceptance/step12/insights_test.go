package step12_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

const (
	windowFrom = "2026-11-26T00:00:00Z"
	windowTo   = "2026-11-27T00:00:00Z"
)

func insightPath(name, from, to string) string {
	return "/v1/insights/" + name + "?from=" + from + "&to=" + to
}

// decision stores one claim or admit decision with the wait split it recorded.
func (f *fixture) decision(t *testing.T, n int, kind string, task int, run any, ts, stage string, waited, paused, retry, contention int) {
	t.Helper()
	p := object{"waited_s": waited, "wait": object{"paused_s": paused, "retry_backoff_s": retry, "contention_s": contention}}
	if kind == "task.claimed" {
		p["stage"] = stage
	}
	var runID any
	if run != nil {
		runID = id(run.(int))
	}
	write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,payload_json)
 VALUES(?,?,?,?,?,'system','engine',?)`, id(n), ts, kind, id(task), runID, encoded(t, p))
}

// insightFixture holds ended runs of two tasks inside the window, one outside
// it, and the wait decisions around them.
func insightFixture(t *testing.T) *fixture {
	f := setup(t)
	f.task(t, f.db, 10, "running", "execute", "p2", nil, f.decl.Ref)
	f.task(t, f.db, 11, "running", "execute", "p2", nil, f.decl.Ref)
	f.task(t, f.db, 12, "running", "execute", "p2", nil, f.decl.Ref)
	// Two invocations on a run make a join that repeats the run's row.
	f.seedRun(t, runSeed{n: 100, task: 10, attempt: 1, stage: "execute", state: "failed", failure: "transient", runningS: 10,
		ended: plus(time.Hour), invs: costs("0.1", "0.2")})
	f.seedRun(t, runSeed{n: 101, task: 10, attempt: 2, stage: "execute", state: "succeeded", runningS: 20,
		ended: plus(2 * time.Hour), invs: costs("0.7")})
	write(t, f.db, `UPDATE stage_runs SET broker_ref='{"reservation":"settled"}', broker_status='ended',
		broker_reason='released', broker_version=2, broker_settled=1, broker_waited_ms=1500 WHERE id=?`, id(100))
	write(t, f.db, `UPDATE stage_runs SET broker_ref='{"reservation":"unsettled"}', broker_status='held',
		broker_version=1, broker_settled=0, broker_waited_ms=500 WHERE id=?`, id(101))
	f.seedRun(t, runSeed{n: 110, task: 11, attempt: 1, stage: "execute", state: "failed", failure: "limit", runningS: 30, ended: plus(3 * time.Hour)})
	f.seedRun(t, runSeed{n: 111, task: 11, attempt: 1, stage: "deliver", state: "succeeded", runningS: 5, ended: plus(3 * time.Hour)})
	f.seedRun(t, runSeed{n: 120, task: 12, attempt: 1, stage: "execute", state: "failed", failure: "transient", runningS: 999,
		ended: plus(48 * time.Hour), invs: costs("9")})
	f.decision(t, 7001, "task.claimed", 10, nil, plus(time.Minute), "execute", 100, 10, 20, 70)
	f.decision(t, 7002, "stage_run.admitted", 10, 100, plus(2*time.Minute), "", 6, 0, 1, 5)
	f.decision(t, 7003, "stage_run.admitted", 10, 101, plus(3*time.Minute), "", 4, 0, 4, 0)
	f.decision(t, 7004, "stage_run.admitted", 11, 111, plus(4*time.Minute), "", 3, 0, 0, 3)
	f.decision(t, 7005, "task.claimed", 10, nil, plus(48*time.Hour), "execute", 999, 999, 999, 999)
	return f
}

func rowFor(t *testing.T, doc object, workType, stage string, class any) object {
	t.Helper()
	for _, r := range list(t, doc["rows"]) {
		row := r.(object)
		if row["stage"] == any(stage) && row["work_type"] == any(workType) && row["failure_class"] == class {
			return row
		}
	}
	t.Fatalf("no row %s/%s/%v in %v", workType, stage, class, doc["rows"])
	return nil
}

// TestInsightUsageByWorkTypeAndStage pins AC-3 (the usage insight replacing
// cost, AC-6's sums kept): grouped by work_type then stage, the reported usage
// sums exactly over every invocation of the runs that ended inside the window,
// runs count each run once however many invocations it has, and a group whose
// runs have no invocation has null usage. With no catalog the route's model is
// listed unresolved and nothing is priced.
// INV-8
func TestInsightUsageByWorkTypeAndStage(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	doc := read(t, h, insightPath("usage", windowFrom, windowTo)+"&group_by=work_type,stage", schemaInsight)
	want(t, doc["schema"], any("faro.api.v1.insight"))
	want(t, doc["name"], any("usage"))
	want(t, encoded(t, doc["group_by"]), `["work_type","stage"]`)
	want(t, len(list(t, doc["rows"])), 2)

	exec := usageRow(t, doc, "research", "execute")
	want(t, encoded(t, exec["group"]), `[{"dimension":"work_type","value":"research"},{"dimension":"stage","value":"execute"}]`)
	want(t, integer(t, exec["runs"]), 3)
	want(t, integer(t, exec["invocations"]), 3)
	usage := exec["usage"].(object)
	wantCost(t, usage["cost_usd"], "1.0")
	want(t, integer(t, usage["input_tokens"]), 30)
	want(t, integer(t, usage["output_tokens"]), 15)
	want(t, integer(t, usage["cache_read_tokens"]), 6)
	want(t, integer(t, usage["cache_write_tokens"]), 3)
	want(t, usage["reasoning_tokens"], nil)
	want(t, usage["partial"], any(false))
	wantEstimate(t, exec["estimate"], "", false, unpriced{"pinned-model", "unresolved"})
	for _, k := range []string{"running_s_p50", "running_s_p90", "waited_s", "wait", "broker_waited_ms",
		"failure_class", "first_attempts", "first_pass", "landed", "rounds_to_land"} {
		want(t, exec[k], nil)
	}

	deliver := usageRow(t, doc, "research", "deliver")
	want(t, integer(t, deliver["runs"]), 1)
	want(t, integer(t, deliver["invocations"]), 0)
	want(t, deliver["usage"], nil)
}

// TestInsightTime pins AC-6: every ended run contributes to the
// nearest-rank percentiles, only settled broker waits contribute to the wait
// sum, and each decision counts once regardless of invocation count.
func TestInsightTime(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	doc := read(t, h, insightPath("time", windowFrom, windowTo), schemaInsight)
	want(t, doc["name"], any("time"))
	want(t, len(list(t, doc["rows"])), 2)
	// AC-3: grouping and estimates belong to the usage insight alone.
	want(t, doc["group_by"], nil)

	exec := rowFor(t, doc, "research", "execute", nil)
	want(t, integer(t, exec["runs"]), 3)
	want(t, integer(t, exec["running_s_p50"]), 20)
	want(t, integer(t, exec["running_s_p90"]), 30)
	want(t, integer(t, exec["waited_s"]), 110)
	want(t, encoded(t, exec["wait"]), encoded(t, object{"paused_s": 10, "retry_backoff_s": 25, "contention_s": 75}))
	want(t, integer(t, exec["broker_waited_ms"]), 1500)
	want(t, exec["usage"], nil)
	for _, k := range []string{"group", "invocations", "estimate"} {
		want(t, exec[k], nil)
	}

	deliver := rowFor(t, doc, "research", "deliver", nil)
	want(t, integer(t, deliver["running_s_p50"]), 5)
	want(t, integer(t, deliver["running_s_p90"]), 5)
	want(t, integer(t, deliver["waited_s"]), 3)
	want(t, encoded(t, deliver["wait"]), encoded(t, object{"paused_s": 0, "retry_backoff_s": 0, "contention_s": 3}))
	want(t, deliver["broker_waited_ms"], nil)
}

// TestInsightTimePercentileRanks pins AC-6: ten runs of 1 to 10 seconds give
// p50 5 and p90 9.
func TestInsightTimePercentileRanks(t *testing.T) {
	f := setup(t)
	for n := 1; n <= 10; n++ {
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: "execute", state: "succeeded", runningS: 11 - n, ended: plus(time.Hour)})
	}
	doc := read(t, f.reads(at(plus(24*time.Hour))), insightPath("time", windowFrom, windowTo), schemaInsight)
	row := rowFor(t, doc, "research", "execute", nil)
	want(t, integer(t, row["running_s_p50"]), 5)
	want(t, integer(t, row["running_s_p90"]), 9)
}

// TestInsightFailureRate pins AC-6: runs and failed runs per stage kind and
// failure class, with the kind in `stage` and no work type; non-failures share
// the null class; ordered by kind then class with null first.
func TestInsightFailureRate(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	doc := read(t, h, insightPath("failure_rate", windowFrom, windowTo), schemaInsight)
	want(t, doc["name"], any("failure_rate"))
	type group struct {
		stage string
		class any
		runs  int
		fails int
	}
	groups := []group{{"deliver", nil, 1, 0}, {"execute", nil, 1, 0}, {"execute", "limit", 1, 1}, {"execute", "transient", 1, 1}}
	rows := list(t, doc["rows"])
	want(t, len(rows), len(groups))
	for i, g := range groups {
		row := rows[i].(object)
		want(t, row["stage"], any(g.stage))
		want(t, row["failure_class"], g.class)
		want(t, row["work_type"], nil)
		want(t, integer(t, row["runs"]), g.runs)
		want(t, integer(t, row["failed"]), g.fails)
		want(t, row["usage"], nil)
		want(t, row["running_s_p50"], nil)
	}
}

// TestInsightWindow pins AC-6: the window is closed at both ends and compared
// as instants, so a bound written without fractions still orders correctly
// against stored nanosecond timestamps .
// INV-7
func TestInsightWindow(t *testing.T) {
	f := setup(t)
	ends := []string{
		"2026-11-26T01:00:00.000000000Z", // on `to`
		"2026-11-26T01:00:00.500000000Z", // after `to`, though ".5Z" sorts below "Z" as text
		"2026-11-26T00:00:00.000000000Z", // on `from`
		"2026-11-25T23:59:59.999999999Z", // before `from`
	}
	for i, end := range ends {
		f.task(t, f.db, 10+i, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: (10 + i) * 10, task: 10 + i, attempt: 1, stage: "execute", state: "succeeded", runningS: 1 + i, ended: end})
	}
	h := f.reads(at(plus(24 * time.Hour)))
	doc := read(t, h, insightPath("time", "2026-11-26T00:00:00Z", "2026-11-26T01:00:00Z"), schemaInsight)
	row := rowFor(t, doc, "research", "execute", nil)
	want(t, integer(t, row["runs"]), 2)
	want(t, integer(t, row["running_s_p90"]), 3)
	for _, bound := range []string{"from", "to"} {
		parsed, err := time.Parse(time.RFC3339Nano, doc[bound].(string))
		must(t, err)
		want(t, parsed.Equal(instant("2026-11-26T00:00:00Z")) || parsed.Equal(instant("2026-11-26T01:00:00Z")), true)
	}

	empty := read(t, h, insightPath("usage", "2030-01-01T00:00:00Z", "2030-01-02T00:00:00Z")+"&group_by=model", schemaInsight)
	want(t, encoded(t, empty["rows"]), "[]")
}

// TestInsightRejectsBadQueries pins AC-6: both bounds are required timestamps
// with from not after to, and nothing else is accepted.
// INV-3
func TestInsightRejectsBadQueries(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	base := "/v1/insights/usage?"
	for _, q := range []string{
		"", "from=" + windowFrom, "to=" + windowTo, "from=yesterday&to=" + windowTo, "from=" + windowFrom + "&to=tomorrow",
		"from=2026-11-26&to=2026-11-27", "from=" + windowTo + "&to=" + windowFrom, "from=&to=",
		"from=" + windowFrom + "&to=" + windowTo + "&limit=5", "from=" + windowFrom + "&from=" + windowFrom + "&to=" + windowTo,
		"from=" + windowFrom + "&to=" + windowTo + "&from=%ZZ",
	} {
		t.Run(q, func(t *testing.T) {
			refuse(t, h, base+q, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	// A zero-width window is valid.
	read(t, h, insightPath("usage", windowFrom, windowFrom), schemaInsight)
	var _ contract.UUID
}

func modelRowFor(t *testing.T, doc object, model, stage, tier string) object {
	t.Helper()
	for _, r := range list(t, doc["rows"]) {
		row := r.(object)
		if row["model"] == any(model) && row["stage"] == any(stage) && row["tier"] == any(tier) {
			return row
		}
	}
	t.Fatalf("no models row %s/%s/%s in %v", model, stage, tier, doc["rows"])
	return nil
}

// TestInsightModels pins AC-3: GET /v1/insights/models aggregates ended agent
// runs in the closed [from, to] window by resolved_model x stage x tasks.tier,
// excluding CLI-less runs, computing first_attempts, first_pass (attempt-1
// succeeded with no attempt 2), landed (last attempt succeeded on a done task),
// rounds_to_land (sum of attempts on landed runs), exact usage and wall-time
// p50/p90.
// INV-7, INV-8
func TestInsightModels(t *testing.T) {
	f := setup(t)
	markDone := func(taskN int, tier string) {
		write(t, f.db, `UPDATE tasks SET tier=?, state='done', closed_at=?, outcome_code='delivered',
			outcome_json='{"code":"delivered","delivery_ref":"refs/heads/main@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","gate_id":null}'
			WHERE id=?`, tier, plus(4*time.Hour), id(taskN))
	}
	setModel := func(runN int, model string) {
		write(t, f.db, `UPDATE stage_runs SET resolved_model=? WHERE id=?`, model, id(runN))
	}

	// Task 10 (done, M): attempt 1 succeeded, no attempt 2 -> first_pass=1, landed=1, rounds=1.
	// Two invocations on this run verify exact decimal cost and single run/running_s count.
	f.task(t, f.db, 10, "running", "execute", "p2", nil, f.decl.Ref)
	markDone(10, "M")
	f.seedRun(t, runSeed{n: 200, task: 10, attempt: 1, stage: "execute", state: "succeeded", runningS: 10,
		ended: "2026-11-26T00:00:00.000000000Z", invs: costs("0.1", "0.2")})
	setModel(200, "model-a")

	// Task 11 (done, M): attempt 1 succeeded, then attempt 2 also ran and succeeded ->
	// attempt 1 is NOT first_pass (later attempt exists); attempt 2 is landed with rounds=2.
	f.task(t, f.db, 11, "running", "execute", "p2", nil, f.decl.Ref)
	markDone(11, "M")
	f.seedRun(t, runSeed{n: 201, task: 11, attempt: 1, stage: "execute", state: "succeeded", runningS: 20,
		ended: plus(time.Hour), invs: costs("0.3")})
	setModel(201, "model-a")
	f.seedRun(t, runSeed{n: 202, task: 11, attempt: 2, stage: "execute", state: "succeeded", runningS: 30,
		ended: plus(2 * time.Hour), invs: costs("0.4")})
	setModel(202, "model-a")

	// Task 12 (done, M): attempt 1 failed, attempt 2 succeeded ->
	// attempt 1 is first_attempt (not first_pass); attempt 2 is landed with rounds=2.
	f.task(t, f.db, 12, "running", "execute", "p2", nil, f.decl.Ref)
	markDone(12, "M")
	f.seedRun(t, runSeed{n: 203, task: 12, attempt: 1, stage: "execute", state: "failed", failure: "transient", runningS: 40,
		ended: plus(2 * time.Hour)})
	setModel(203, "model-a")
	f.seedRun(t, runSeed{n: 204, task: 12, attempt: 2, stage: "execute", state: "succeeded", runningS: 50,
		ended: "2026-11-27T00:00:00.000000000Z"})
	setModel(204, "model-a")

	// Task 13 (running, M): attempt 1 succeeded, no attempt 2 -> first_pass=1, but NOT landed (task not done).
	f.task(t, f.db, 13, "running", "execute", "p2", nil, f.decl.Ref)
	write(t, f.db, `UPDATE tasks SET tier='M' WHERE id=?`, id(13))
	f.seedRun(t, runSeed{n: 205, task: 13, attempt: 1, stage: "execute", state: "succeeded", runningS: 60,
		ended: plus(3 * time.Hour)})
	setModel(205, "model-a")

	// Task 14 (done, S): different tier & model -> separate row.
	f.task(t, f.db, 14, "running", "execute", "p2", nil, f.decl.Ref)
	markDone(14, "S")
	f.seedRun(t, runSeed{n: 206, task: 14, attempt: 1, stage: "execute", state: "succeeded", runningS: 15,
		ended: plus(time.Hour), invs: costs("0.05")})
	setModel(206, "model-b")

	// CLI-less non-agent run (deliver) inside window: must be excluded.
	f.seedRun(t, runSeed{n: 207, task: 14, attempt: 1, stage: "deliver", state: "succeeded", runningS: 5,
		ended: plus(2 * time.Hour)})
	write(t, f.db, `UPDATE stage_runs SET resolved_cli=NULL, resolved_model=NULL, resolved_effort=NULL,
		route_source=NULL, account_id=NULL WHERE id=?`, id(207))

	// Outside window (after `to` by 500ms, and before `from` by 1ns): must be excluded.
	f.task(t, f.db, 15, "running", "execute", "p2", nil, f.decl.Ref)
	markDone(15, "M")
	f.seedRun(t, runSeed{n: 208, task: 15, attempt: 1, stage: "execute", state: "succeeded", runningS: 999,
		ended: "2026-11-27T00:00:00.500000000Z", invs: costs("99")})
	setModel(208, "model-a")
	f.seedRun(t, runSeed{n: 209, task: 15, attempt: 2, stage: "execute", state: "succeeded", runningS: 999,
		ended: "2026-11-25T23:59:59.999999999Z", invs: costs("99")})
	setModel(209, "model-a")

	h := f.reads(at(plus(72 * time.Hour)))
	doc := read(t, h, insightPath("models", windowFrom, windowTo), schemaInsight)
	want(t, doc["schema"], any("faro.api.v1.insight"))
	want(t, doc["name"], any("models"))
	want(t, doc["group_by"], nil)
	want(t, len(list(t, doc["rows"])), 2)

	rowA := modelRowFor(t, doc, "model-a", "execute", "M")
	want(t, integer(t, rowA["runs"]), 6)
	want(t, integer(t, rowA["first_attempts"]), 4)
	want(t, integer(t, rowA["first_pass"]), 2)
	want(t, integer(t, rowA["landed"]), 3)
	want(t, integer(t, rowA["rounds_to_land"]), 5) // 1 + 2 + 2
	// Sorted running_s: [10, 20, 30, 40, 50, 60] -> p50 = rank 3 (30), p90 = rank 6 (60).
	want(t, integer(t, rowA["running_s_p50"]), 30)
	want(t, integer(t, rowA["running_s_p90"]), 60)
	usageA := rowA["usage"].(object)
	wantCost(t, usageA["cost_usd"], "1.0") // 0.1 + 0.2 + 0.3 + 0.4
	want(t, integer(t, usageA["input_tokens"]), 40)
	want(t, integer(t, usageA["output_tokens"]), 20)
	for _, k := range []string{"work_type", "failure_class", "waited_s", "wait", "broker_waited_ms"} {
		want(t, rowA[k], nil)
	}

	rowB := modelRowFor(t, doc, "model-b", "execute", "S")
	want(t, integer(t, rowB["runs"]), 1)
	want(t, integer(t, rowB["first_attempts"]), 1)
	want(t, integer(t, rowB["first_pass"]), 1)
	want(t, integer(t, rowB["landed"]), 1)
	want(t, integer(t, rowB["rounds_to_land"]), 1)
	want(t, integer(t, rowB["running_s_p50"]), 15)
	want(t, integer(t, rowB["running_s_p90"]), 15)
	wantCost(t, rowB["usage"].(object)["cost_usd"], "0.05")
}
