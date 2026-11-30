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
		broker_reason='released', broker_generation=0, broker_version=2, broker_settled=1, broker_waited_ms=1500 WHERE id=?`, id(100))
	write(t, f.db, `UPDATE stage_runs SET broker_ref='{"reservation":"unsettled"}', broker_status='held',
		broker_generation=0, broker_version=1, broker_settled=0, broker_waited_ms=500 WHERE id=?`, id(101))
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

// TestInsightCost pins AC-6: cost sums exactly over every invocation of the
// runs that ended inside the window, per work type and stage, ordered by work
// type then stage; a stage whose runs have no invocation has null usage.
// INV-8
func TestInsightCost(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	doc := read(t, h, insightPath("cost", windowFrom, windowTo), schemaInsight)
	want(t, doc["schema"], any("faro.api.v1.insight"))
	want(t, doc["name"], any("cost"))
	want(t, len(list(t, doc["rows"])), 2)
	first, second := list(t, doc["rows"])[0].(object), list(t, doc["rows"])[1].(object)
	want(t, first["stage"], any("deliver"))
	want(t, second["stage"], any("execute"))

	exec := rowFor(t, doc, "research", "execute", nil)
	want(t, integer(t, exec["runs"]), 3)
	usage := exec["usage"].(object)
	wantCost(t, usage["cost_usd"], "1.0")
	want(t, integer(t, usage["input_tokens"]), 30)
	want(t, integer(t, usage["output_tokens"]), 15)
	want(t, integer(t, usage["cache_read_tokens"]), 6)
	want(t, integer(t, usage["cache_write_tokens"]), 3)
	want(t, usage["reasoning_tokens"], nil)
	want(t, usage["partial"], any(false))
	for _, k := range []string{"running_s_p50", "running_s_p90", "waited_s", "wait", "broker_waited_ms"} {
		want(t, exec[k], nil)
	}

	deliver := rowFor(t, doc, "research", "deliver", nil)
	want(t, integer(t, deliver["runs"]), 1)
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

	exec := rowFor(t, doc, "research", "execute", nil)
	want(t, integer(t, exec["runs"]), 3)
	want(t, integer(t, exec["running_s_p50"]), 20)
	want(t, integer(t, exec["running_s_p90"]), 30)
	want(t, integer(t, exec["waited_s"]), 110)
	want(t, encoded(t, exec["wait"]), encoded(t, object{"paused_s": 10, "retry_backoff_s": 25, "contention_s": 75}))
	want(t, integer(t, exec["broker_waited_ms"]), 1500)
	want(t, exec["usage"], nil)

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

	empty := read(t, h, insightPath("cost", "2030-01-01T00:00:00Z", "2030-01-02T00:00:00Z"), schemaInsight)
	want(t, encoded(t, empty["rows"]), "[]")
}

// TestInsightRejectsBadQueries pins AC-6: both bounds are required timestamps
// with from not after to, and nothing else is accepted.
// INV-3
func TestInsightRejectsBadQueries(t *testing.T) {
	h := insightFixture(t).reads(at(plus(72 * time.Hour)))
	base := "/v1/insights/cost?"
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
	read(t, h, insightPath("cost", windowFrom, windowFrom), schemaInsight)
	var _ contract.UUID
}
