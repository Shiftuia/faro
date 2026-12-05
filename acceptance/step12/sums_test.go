package step12_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
)

// TestExactDecimalSums pins AC-7: costs are added as exact decimals in Go
// whatever their notation, per run, per task and per insight group, and none
// is rounded through a float.
// INV-8
func TestExactDecimalSums(t *testing.T) {
	f := setup(t)
	task, runs := f.costTask(t, 10, []int{10, 20, 30},
		costs("0.1", "0.2"),
		costs("1e-7", "2.50", "1.5e2", "0.25E1"),
		costs("12345678901234567.89", "0.01"))
	h := f.reads(at(minute))
	detail := read(t, h, "/v1/tasks/"+string(task), schemaTask)

	for i, expected := range []string{"0.3", "155.0000001", "12345678901234567.90"} {
		run := find(t, detail["stage_runs"], "id", string(runs[i]))
		wantCost(t, run["usage"].(object)["cost_usd"], expected)
		row := find(t, detail["timeline"], "stage_run_id", string(runs[i]))
		wantCost(t, row["usage"].(object)["cost_usd"], expected)
		alone := read(t, h, "/v1/stage-runs/"+string(runs[i]), schemaStageRun)
		wantCost(t, alone["usage"].(object)["cost_usd"], expected)
	}
	wantCost(t, detail["totals"].(object)["usage"].(object)["cost_usd"], "12345678901234723.2000001")
	want(t, integer(t, detail["totals"].(object)["usage"].(object)["input_tokens"]), 10*(2+4+2))
}

// TestCostNullAndPartial pins AC-7: all-NULL costs sum to null, a NULL beside
// a number adds nothing, reasoning tokens are null until one invocation
// reports them, partial is sticky, and a task with no invocation has zero
// tokens and null cost.
// INV-8
func TestCostNullAndPartial(t *testing.T) {
	f := setup(t)
	bare, _ := f.costTask(t, 10, []int{0})
	nulls, runs := f.costTask(t, 11, []int{5, 5}, costs(nil, nil), costs(nil))
	mixed, _ := f.costTask(t, 12, []int{5}, []invSeed{{cost: nil, reasoning: 2}, {cost: "0.4", reasoning: 3, partial: true}, {cost: nil}})
	h := f.reads(at(minute))

	usage := read(t, h, "/v1/tasks/"+string(bare), schemaTask)["totals"].(object)["usage"].(object)
	for _, k := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens"} {
		want(t, integer(t, usage[k]), 0)
	}
	want(t, usage["cost_usd"], nil)
	want(t, usage["reasoning_tokens"], nil)
	want(t, usage["partial"], any(false))

	d := read(t, h, "/v1/tasks/"+string(nulls), schemaTask)
	u := d["totals"].(object)["usage"].(object)
	want(t, u["cost_usd"], nil)
	want(t, u["reasoning_tokens"], nil)
	want(t, integer(t, u["input_tokens"]), 30)
	want(t, find(t, d["stage_runs"], "id", string(runs[0]))["usage"].(object)["cost_usd"], nil)
	want(t, find(t, d["stage_runs"], "id", string(runs[2]))["usage"], nil)

	m := read(t, h, "/v1/tasks/"+string(mixed), schemaTask)["totals"].(object)["usage"].(object)
	wantCost(t, m["cost_usd"], "0.4")
	want(t, integer(t, m["reasoning_tokens"]), 5)
	want(t, m["partial"], any(true))
}

// TestTotalsRunningOnce pins AC-7: a task's running seconds are the sum over
// its runs, each counted once, however many invocations a run has and also
// when a run has none; the timeline and totals agree.
func TestTotalsRunningOnce(t *testing.T) {
	f := setup(t)
	task, runs := f.costTask(t, 10, []int{100, 20, 7},
		costs("0.1", "0.1", "0.1"), costs("0.1", "0.1"), nil)
	d := read(t, f.reads(at(minute)), "/v1/tasks/"+string(task), schemaTask)
	totals := d["totals"].(object)
	want(t, integer(t, totals["running_s"]), 127)
	sum := 0
	for _, row := range list(t, d["timeline"]) {
		sum += integer(t, row.(object)["running_s"])
	}
	want(t, sum, 127)
	want(t, integer(t, find(t, d["timeline"], "stage_run_id", string(runs[2]))["running_s"]), 7)
	want(t, integer(t, totals["usage"].(object)["input_tokens"]), 50)
	wantCost(t, totals["usage"].(object)["cost_usd"], "0.5")
	// A neighbouring task with a different number of invocations is unaffected.
	other, _ := f.costTask(t, 11, []int{3}, costs("1", "1", "1", "1"))
	o := read(t, f.reads(at(minute)), "/v1/tasks/"+string(other), schemaTask)
	want(t, integer(t, o["totals"].(object)["running_s"]), 3)
}

// TestDecimalExponentAndCarry pins AC-7 and X-18: valid exponent magnitudes
// are independent of zero padding, and only the final sum needs to fit on
// the wire. The same stored costs feed the worker's stage-run reader.
// INV-8
func TestDecimalExponentAndCarry(t *testing.T) {
	carry := costs("1e33", "1", "9e32", "99999999999999999999999999999999")
	for _, c := range []struct {
		name, total string
		runs        [][]invSeed
		first       string
	}{
		{"zero-padded exponent", "10.5", [][]invSeed{costs("1e0000001", "0.5")}, "10.5"},
		{"positive bound", "3e1000", [][]invSeed{costs("1e1000", "2e1000")}, "3e1000"},
		{"negative bound", "3e-1000", [][]invSeed{costs("1e-1000", "2e-1000")}, "3e-1000"},
		{"carry within a run", "2e33", [][]invSeed{carry}, "2e33"},
		{"carry across runs", "2e33", [][]invSeed{carry[:1], carry[1:2], carry[2:3], carry[3:]}, "1e33"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			task, runs := f.costTask(t, 10, make([]int, len(c.runs)), c.runs...)
			h := f.reads(at(minute))
			t.Run("stage run", func(t *testing.T) {
				doc := read(t, h, "/v1/stage-runs/"+string(runs[0]), schemaStageRun)
				wantCost(t, doc["usage"].(object)["cost_usd"], c.first)
			})
			t.Run("worker read", func(t *testing.T) {
				run, err := f.engine(at(minute)).StageRun(t.Context(), runs[0])
				must(t, err)
				if run.Usage == nil || run.Usage.CostUSD == nil {
					t.Fatal("missing cost in run usage")
				}
				wantCost(t, json.Number(*run.Usage.CostUSD), c.first)
			})
			t.Run("task", func(t *testing.T) {
				doc := read(t, h, "/v1/tasks/"+string(task), schemaTask)
				wantCost(t, doc["totals"].(object)["usage"].(object)["cost_usd"], c.total)
			})
			t.Run("insight", func(t *testing.T) {
				doc := read(t, h, insightPath("cost", windowFrom, windowTo), schemaInsight)
				wantCost(t, rowFor(t, doc, "research", "execute", nil)["usage"].(object)["cost_usd"], c.total)
			})
		})
	}
}

// readGuarded serves one GET under a watchdog and an allocation budget.
func readGuarded(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- get(t, h, path, token) }()
	w := livewait.Recv(t, done, "GET "+path+" (stalled?)", nil)
	runtime.ReadMemStats(&after)
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 256<<20 {
		t.Fatalf("GET %s allocated %d MiB", path, grown>>20)
	}
	return w
}

// wantLiteralOrRefusal accepts the two honest outcomes for a sum that is one
// huge literal: the literal itself, or a typed internal error.
func wantLiteralOrRefusal(t *testing.T, w *httptest.ResponseRecorder, path, schema, literal string, cost func(object) any) {
	t.Helper()
	if w.Code != http.StatusOK {
		wantReadError(t, w, path, http.StatusInternalServerError, "internal")
		return
	}
	want(t, cost(readOK(t, w, path, schema)), any(json.Number(literal)))
}

// TestHugeExponentCost pins AC-7 and X-18: a 32-character literal with a huge
// exponent is never expanded. Every read finishes at once within a small
// allocation budget. A sum that is that one literal is served as the literal
// or refused with a typed internal error, a sum that cannot be written exactly
// in 32 characters is refused, and no read serves a rounded or zero cost. A
// task without such a literal reads normally beside them.
// INV-3
func TestHugeExponentCost(t *testing.T) {
	const maxWidth = "1e999999999999999999999999999999"
	want(t, len(maxWidth), 32)
	for _, literal := range []string{maxWidth, "1e999999999", "9e-999999999", "1.5e+99999999", "5E99999999999", "1e1001", "1e-1001"} {
		t.Run(literal, func(t *testing.T) {
			f := setup(t)
			ordinary, _ := f.costTask(t, 10, []int{5}, costs("0.5"))
			sole, soleRuns := f.costTask(t, 20, []int{5}, costs(literal))
			mixed, mixedRuns := f.costTask(t, 30, []int{5}, costs(literal, "0.1"))
			h := f.reads(at(minute))

			runCost := func(o object) any { return o["usage"].(object)["cost_usd"] }
			totalCost := func(o object) any { return o["totals"].(object)["usage"].(object)["cost_usd"] }
			taskPath := "/v1/tasks/" + string(sole)
			runPath := "/v1/stage-runs/" + string(soleRuns[0])
			wantLiteralOrRefusal(t, readGuarded(t, h, taskPath), taskPath, schemaTask, literal, totalCost)
			wantLiteralOrRefusal(t, readGuarded(t, h, runPath), runPath, schemaStageRun, literal, runCost)

			// The queue sums every account's last 24 h and 7 d, which here hold the ordinary cost beside the
			// literal: a sum no 32-character literal can write, so the whole queue read is refused. The task
			// list sums each listed task's usage, the mixed one's included, and is refused the same way.
			for _, path := range []string{
				"/v1/tasks/" + string(mixed),
				"/v1/stage-runs/" + string(mixedRuns[0]),
				insightPath("cost", windowFrom, windowTo),
				"/v1/queue",
				"/v1/tasks",
			} {
				wantReadError(t, readGuarded(t, h, path), path, http.StatusInternalServerError, "internal")
			}

			read(t, h, "/v1/tasks/"+string(ordinary), schemaTask)
			// A page holding only the ordinary task, the oldest, reads.
			older := scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", sole)
			page := read(t, h, "/v1/tasks?before_seq="+strconv.Itoa(older), schemaTaskList)
			want(t, len(summaries(t, page)), 1)
			want(t, summaries(t, page)[0]["id"], any(string(ordinary)))
		})
	}
}

// TestUnrepresentableDecimalSum pins AC-7: individually valid costs can
// produce a final sum wider than the wire format, which must fail closed.
func TestUnrepresentableDecimalSum(t *testing.T) {
	f := setup(t)
	task, runs := f.costTask(t, 10, []int{5, 5}, costs("1e1000"), costs("0.1"))
	h := f.reads(at(minute))
	for i, literal := range []string{"1e1000", "0.1"} {
		doc := read(t, h, "/v1/stage-runs/"+string(runs[i]), schemaStageRun)
		wantCost(t, doc["usage"].(object)["cost_usd"], literal)
	}
	for _, path := range []string{"/v1/tasks/" + string(task), insightPath("cost", windowFrom, windowTo)} {
		refuse(t, h, path, "Bearer "+token, http.StatusInternalServerError, "internal")
	}
}
