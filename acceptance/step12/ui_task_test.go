package step12_test

import (
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// devRun is one stored run of a dev.repo-lite task: its stage, attempt and
// state, a succeeded run's routing key, a failed run's class, its start and
// end as offsets from epoch (no end while it is live), its stored running_s,
// its invocations and, for a check, the log tail of its result.
type devRun struct {
	stage, state     string
	attempt          int
	outcome, failure string
	start, end       time.Duration
	live             bool
	runningS         int
	invs             []invSeed
	log              string
}

// devTask stores dev.repo-lite task n in state with its runs in order, run i
// of them with id n*10+i.
func (f *fixture) devTask(t *testing.T, n int, state string, runs ...devRun) contract.UUID {
	t.Helper()
	stored, current := state, ""
	if state == "done" || state == "cancelled" {
		stored = "running"
	}
	if len(runs) > 0 {
		current = runs[len(runs)-1].stage
	}
	f.task(t, f.db, n, stored, current, "p2", nil, f.types["dev.repo-lite"].Ref)
	for i, r := range runs {
		s := runSeed{n: n*10 + i, task: n, attempt: r.attempt, stage: r.stage, state: r.state, failure: r.failure,
			runningS: r.runningS, invs: r.invs, routed: r.stage == "implement"}
		if r.stage == "implement" {
			s.kind = "execute"
		}
		if r.state != "waiting" {
			s.started = plus(r.start)
		}
		if !r.live && r.state != "waiting" {
			s.ended = plus(r.end)
		}
		f.seedRun(t, s)
		run := id(n*10 + i)
		switch {
		case r.stage == "check" && r.state == "succeeded":
			result := example[object](t, "result-check.passed")
			result["status"], result["log_tail"] = r.outcome, r.log
			if r.outcome == "failed" {
				result["exit_code"] = 2
			}
			write(t, f.db, "UPDATE stage_runs SET result_json=?, result_schema='faro/result.check.v1', routing_key=? WHERE id=?",
				encoded(t, result), r.outcome, run)
		case r.stage == "implement" && r.state == "succeeded" && r.outcome == "blocked":
			write(t, f.db, "UPDATE stage_runs SET result_schema='faro/result.dev.v2', routing_key='blocked' WHERE id=?", run)
		}
	}
	return contract.UUID(id(n))
}

// loopNow is when the read of loopTask is taken: its second check has run
// 90 s.
const loopNow = 21*time.Minute + 30*time.Second

// loopTask stores running task 70: implement done, check red after 2m 41s,
// implement failed without an invocation after 45 s and retried, implement
// done, and a second check live since 20 min. Their running times at loopNow
// are 40, 161, 45, 30 and 90 s.
func (f *fixture) loopTask(t *testing.T) contract.UUID {
	t.Helper()
	return f.devTask(t, 70, "running",
		devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "done", start: 0, end: 10 * time.Minute,
			runningS: 40, invs: costs("0.1")},
		devRun{stage: "check", attempt: 1, state: "succeeded", outcome: "failed", start: 10 * time.Minute,
			end: 10*time.Minute + 161*time.Second, log: "first failure line\n"},
		devRun{stage: "implement", attempt: 2, state: "failed", failure: "transient", start: 13 * time.Minute,
			end: 13*time.Minute + 45*time.Second},
		devRun{stage: "implement", attempt: 3, state: "succeeded", outcome: "done", start: 14 * time.Minute,
			end: 19 * time.Minute, runningS: 30, invs: costs("0.2")},
		devRun{stage: "check", attempt: 2, state: "running", start: 20 * time.Minute, live: true})
}

// commit71 is the commit task 71 delivered.
const commit71 = "0123456789abcdef0123456789abcdef01234567"

// deliveredTask stores task 71, done: implement, a green check and a delivery
// to the task's branch faro/<seq>-<id suffix>, closed at 7 min; its runs ran
// 100, 60 and 10 s.
func (f *fixture) deliveredTask(t *testing.T) contract.UUID {
	t.Helper()
	task := f.devTask(t, 71, "done",
		devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "done", start: 0, end: 5 * time.Minute,
			runningS: 100, invs: costs("0.25")},
		devRun{stage: "check", attempt: 1, state: "succeeded", outcome: "passed", start: 5 * time.Minute,
			end: 6 * time.Minute, log: "all checks passed\n"},
		devRun{stage: "deliver", attempt: 1, state: "succeeded", outcome: "delivered", start: 6 * time.Minute,
			end: 6*time.Minute + 10*time.Second})
	f.closeAt(t, 71, "done", "checked", branchRefOf(t, f, 71, commit71), plus(7*time.Minute))
	return task
}

// detailOf is the task's read as the page's own read answers it.
func detailOf(t *testing.T, f *fixture, now string, task contract.UUID) object {
	t.Helper()
	return read(t, f.reads(at(now)), "/v1/tasks/"+string(task), schemaTask)
}

// runningSeconds are the timeline rows' running_s in order.
func runningSeconds(t *testing.T, detail object) []int {
	t.Helper()
	var out []int
	for _, row := range list(t, detail["timeline"]) {
		out = append(out, integer(t, row.(object)["running_s"]))
	}
	return out
}

// TestTaskReadReportsRealRunningTime pins AC-2 in the read: an ended run
// without an invocation, a check or a run that failed before its agent
// started, reports started to ended; a live run started to the read's
// computed_at, which is the read clock; an ended run with invocations keeps
// its invocations' sum; one that never started 0; the total is the rows'
// sum, and the task's summary in the list read carries the same total.
func TestTaskReadReportsRealRunningTime(t *testing.T) {
	f := pipelineFixture(t)
	loop := f.loopTask(t)
	now := plus(loopNow)
	detail := detailOf(t, f, now, loop)
	want(t, instant(detail["computed_at"].(string)).Equal(instant(now)), true)
	want(t, encoded(t, runningSeconds(t, detail)), encoded(t, []int{40, 161, 45, 30, 90}))
	want(t, integer(t, detail["totals"].(object)["running_s"]), 366)

	t.Run("live agent run", func(t *testing.T) {
		f.runningRoute(t, 77, costs("0.1")...)
		at5m := plus(5 * time.Minute)
		d := detailOf(t, f, at5m, contract.UUID(id(77)))
		want(t, encoded(t, runningSeconds(t, d)), encoded(t, []int{300}))
		want(t, integer(t, d["totals"].(object)["running_s"]), 300)
	})
	t.Run("not started", func(t *testing.T) {
		f.seedTask(t, 78, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "waiting"})
		d := detailOf(t, f, plus(time.Hour), contract.UUID(id(78)))
		want(t, encoded(t, runningSeconds(t, d)), encoded(t, []int{0}))
	})
	t.Run("summary", func(t *testing.T) {
		summary := item(t, read(t, f.reads(at(now)), "/v1/tasks", schemaTaskList), loop)
		want(t, integer(t, summary["running_s"]), 366)
	})
	t.Run("delivery", func(t *testing.T) {
		d := detailOf(t, f, plus(time.Hour), f.deliveredTask(t))
		want(t, encoded(t, runningSeconds(t, d)), encoded(t, []int{100, 60, 10}))
		want(t, integer(t, d["totals"].(object)["running_s"]), 170)
	})
}

// historyRows are the body rows of the task page's history table.
func historyRows(t *testing.T, body string) []string {
	t.Helper()
	var rows []string
	for _, tb := range named(byID(t, body, "history-table"), "tbody") {
		rows = append(rows, named(tb, "tr")...)
	}
	return rows
}

// verdictOf is the one verdict element of a history row.
func verdictOf(t *testing.T, row string) string {
	t.Helper()
	v := withClass(row, "verdict")
	if len(v) != 1 {
		t.Fatalf("%d verdicts in the row, want 1: %s", len(v), row)
	}
	return v[0]
}

// verdictWord is the first word of a verdict element.
func verdictWord(el string) string {
	words := strings.Fields(visible(el))
	if len(words) == 0 {
		return ""
	}
	return words[0]
}

// TestUITaskHistoryShowsOneVerdictPerRun pins AC-2 on the page: every run
// row shows one verdict instead of its state and routing key: a check passed
// (green) or failed (red), an agent run done or blocked, a failed run
// retried when a later attempt of its stage exists and failed otherwise, a
// stopped run cancelled, a live run running.
func TestUITaskHistoryShowsOneVerdictPerRun(t *testing.T) {
	f := pipelineFixture(t)
	loop, delivered := f.loopTask(t), f.deliveredTask(t)
	f.devTask(t, 72, "running", devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "blocked", end: time.Minute})
	f.openGate(t, 72, "decision", 720, nil)
	f.devTask(t, 73, "cancelled", devRun{stage: "implement", attempt: 1, state: "stopped", end: time.Minute})
	f.closeAt(t, 73, "cancelled", "cancelled", nil, plus(2*time.Minute))
	f.devTask(t, 74, "running", devRun{stage: "implement", attempt: 1, state: "failed", failure: "auth", end: time.Minute})
	h := f.screen(at(plus(loopNow)))

	for _, c := range []struct {
		task  contract.UUID
		words []string
	}{
		{loop, []string{"done", "failed", "retried", "done", "running"}},
		{delivered, []string{"done", "passed", "delivered"}},
		{contract.UUID(id(72)), []string{"blocked"}},
		{contract.UUID(id(73)), []string{"cancelled"}},
		{contract.UUID(id(74)), []string{"failed"}},
	} {
		body := page(t, h, "/ui/tasks/"+string(c.task), http.StatusOK)
		rows := historyRows(t, body)
		var words []string
		for _, row := range rows {
			words = append(words, verdictWord(verdictOf(t, row)))
		}
		if !slices.Equal(words, c.words) {
			t.Errorf("task %s verdicts %q, want %q", c.task, words, c.words)
		}
		hides(t, visible(byID(t, body, "history-table")), "succeeded", "stopped")
	}
	loopRows := historyRows(t, page(t, h, "/ui/tasks/"+string(loop), http.StatusOK))
	if !startOf(t, verdictOf(t, loopRows[1])).hasClass("verdict-red") {
		t.Errorf("the failed check's verdict is not red: %s", verdictOf(t, loopRows[1]))
	}
	shows(t, visible(loopRows[2]), "transient")
	green := verdictOf(t, historyRows(t, page(t, h, "/ui/tasks/"+string(delivered), http.StatusOK))[1])
	if !startOf(t, green).hasClass("verdict-green") {
		t.Errorf("the passed check's verdict is not green: %s", green)
	}
}

// TestUITaskHistoryShowsRealDurations pins AC-2's durations: each row reads
// the run's running time from the read as minutes and seconds, a check's
// included, and the header the task's total.
func TestUITaskHistoryShowsRealDurations(t *testing.T) {
	f := pipelineFixture(t)
	loop := f.loopTask(t)
	body := page(t, f.screen(at(plus(loopNow))), "/ui/tasks/"+string(loop), http.StatusOK)
	s := tableOf(t, body, "history-table")
	col := s.column(t, "duration")
	rows := historyRows(t, body)
	for i, expected := range []struct {
		text  string
		value string
	}{{"40s", "40"}, {"2m 41s", "161"}, {"45s", "45"}, {"30s", "30"}, {"1m 30s", "90"}} {
		cell := named(rows[i], "td")[col]
		want(t, visible(cell), expected.text)
		sameDecimal(t, startOf(t, cell).attrs["data-v"], expected.value)
	}
	shows(t, visible(byID(t, body, "task")), "6m 6s")
}

// wantShortTime expects every element titled with the full timestamp ts to
// read as a short local time: the hour and minute in the local zone, the day
// of the month as well when ts is not on now's local day, never the
// timestamp itself.
func wantShortTime(t *testing.T, markup, ts string, now time.Time) {
	t.Helper()
	local, today := instant(ts).In(time.Local), now.In(time.Local)
	sameDay := local.Year() == today.Year() && local.YearDay() == today.YearDay()
	all := tokens(markup)
	found := 0
	for _, k := range all {
		if k.closing || k.attrs["title"] != ts {
			continue
		}
		found++
		text := visible(outer(markup, all, k))
		shows(t, text, local.Format("15:04"))
		hides(t, text, ts, ".000", strconv.Itoa(local.Year())+"-")
		numbers := strings.FieldsFunc(text, func(r rune) bool { return r < '0' || r > '9' })
		hasDay := false
		for _, n := range numbers {
			if v, err := strconv.Atoi(n); err == nil && v == local.Day() {
				hasDay = true
			}
		}
		if !sameDay && !hasDay {
			t.Errorf("%s is not on the day of %s but %q names no day", ts, now, text)
		}
		if sameDay && slices.Contains(numbers, strconv.Itoa(local.Year())) {
			t.Errorf("%s is today but %q names the year", ts, text)
		}
	}
	if found == 0 {
		t.Errorf("no element carries the full timestamp %s as its title in\n%s", ts, markup)
	}
}

// TestUITaskHeaderShowsDeliveryTimesAndTotals pins AC-1's header: title,
// work type, repo, state in words, created, updated and closed as short
// local times with the full timestamps in titles and a relative hint, the
// total cost and running time, and the delivery in its short form: a branch
// as faro/<seq> and a vault note as note #<seq>, each with its short commit,
// the full ref (the note's file name) in a title.
func TestUITaskHeaderShowsDeliveryTimesAndTotals(t *testing.T) {
	f := pipelineFixture(t)
	task := f.deliveredTask(t)
	for _, now := range []string{plus(50 * time.Hour), plus(30 * time.Minute)} {
		detail := detailOf(t, f, now, task)
		record := detail["task"].(object)
		header := byID(t, page(t, f.screen(at(now)), "/ui/tasks/"+string(task), http.StatusOK), "task")
		text := visible(header)
		shows(t, text, record["spec"].(object)["title"].(string), "dev.repo-lite", "hostres", "done", "$0.25", "2m 50s",
			"faro/"+strconv.Itoa(seqOf(t, f, 71)), commit71[:8])
		hides(t, text, "refs/heads/", commit71[:9], branchOf(t, f, 71), "T00:", ".000000000")
		if !slices.Contains(titles(header), branchRefOf(t, f, 71, commit71)) {
			t.Errorf("no title holds the full delivery ref: %q", titles(header))
		}
		for _, field := range []string{"created_at", "updated_at", "closed_at"} {
			wantShortTime(t, header, record[field].(string), instant(now))
		}
	}
	shows(t, visible(byID(t, page(t, f.screen(at(plus(50*time.Hour))), "/ui/tasks/"+string(task), http.StatusOK), "task")), "2d ago")

	t.Run("vault note", func(t *testing.T) {
		f.seedTask(t, 79, "research", "done",
			stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
			stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
		note := noteRefOf(t, f, 79, "notes", "2026-11-26-reclaim", commit71)
		f.closeAt(t, 79, "done", "delivered", note, minute)
		header := byID(t, page(t, f.screen(at(plus(time.Hour))), "/ui/tasks/"+id(79), http.StatusOK), "task")
		shows(t, visible(header), "note #"+strconv.Itoa(seqOf(t, f, 79)), commit71[:8], "research")
		hides(t, visible(header), "notes/", "2026-11-26-reclaim", ".md", commit71[:9])
		if !slices.ContainsFunc(titles(header), func(v string) bool { return strings.Contains(v, noteFileOf(note)) }) {
			t.Errorf("no title holds the note's file name %s: %q", noteFileOf(note), titles(header))
		}
	})
	t.Run("blocked", func(t *testing.T) {
		f.devTask(t, 72, "running", devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "blocked", end: time.Minute})
		f.openGate(t, 72, "decision", 720, nil)
		header := visible(byID(t, page(t, f.screen(at(plus(time.Hour))), "/ui/tasks/"+id(72), http.StatusOK), "task"))
		shows(t, header, "waiting on you")
		hides(t, header, "blocked")
	})
}

// TestUITaskPipelineShowsCirclesWithAttempts pins AC-1's pipeline: the
// screen's circles, one per stage in graph order with the screen's state
// classes (a check waiting for its lease is 'wait', as on Now; task 28898),
// a stage run more than once marked with its attempt count, and the screen's
// legend.
func TestUITaskPipelineShowsCirclesWithAttempts(t *testing.T) {
	f := pipelineFixture(t)
	loop, delivered := f.loopTask(t), f.deliveredTask(t)
	f.devTask(t, 72, "running", devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "blocked", end: time.Minute})
	f.openGate(t, 72, "decision", 720, nil)
	f.devTask(t, 76, "running",
		devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "done", end: time.Minute},
		devRun{stage: "check", attempt: 1, state: "waiting"})
	h := f.screen(at(plus(loopNow)))
	for _, c := range []struct {
		task   contract.UUID
		states []string
		marks  []string
	}{
		{loop, []string{"done", "run", "pending"}, []string{"implement ×3", "check ×2"}},
		{delivered, []string{"done", "done", "done"}, nil},
		{contract.UUID(id(72)), []string{"gate", "pending", "pending"}, nil},
		{contract.UUID(id(76)), []string{"done", "wait", "pending"}, nil},
	} {
		body := page(t, h, "/ui/tasks/"+string(c.task), http.StatusOK)
		pipeline := byID(t, body, "pipeline")
		want(t, encoded(t, nodeStates(pipeline)), encoded(t, c.states))
		for i, stage := range []string{"implement", "check", "deliver"} {
			if titles := nodeTitles(pipeline); !strings.Contains(titles[i], stage) {
				t.Errorf("circle %d is titled %q, not %s", i, titles[i], stage)
			}
		}
		before(t, visible(pipeline), "implement", "check", "deliver")
		shows(t, visible(pipeline), c.marks...)
		hides(t, visible(pipeline), "×1", "×0")
		screenLegend := nodeStates(byID(t, page(t, h, "/ui/", http.StatusOK), "legend"))
		want(t, encoded(t, nodeStates(byID(t, body, "legend"))), encoded(t, screenLegend))
	}
}

// answerLine is the copyable command that answers gate with option.
func answerLine(gate contract.UUID, option contract.Key) string {
	return "faro gate answer " + string(gate) + " " + string(option)
}

// TestUITaskOpenGateShowsAnswerLines pins AC-1's gate: the open gate's kind,
// question and deadline, then each option in order with its label and the
// exact copyable answer line, the recommended (default) one alone marked;
// nothing posts, and a task with no open gate offers no answer line.
func TestUITaskOpenGateShowsAnswerLines(t *testing.T) {
	f := pipelineFixture(t)
	f.devTask(t, 72, "running", devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "blocked", end: time.Minute})
	gateID := f.openGate(t, 72, "decision", 720, nil)
	f.devTask(t, 74, "running", devRun{stage: "implement", attempt: 1, state: "failed", failure: "transient", end: time.Minute})
	f.openGate(t, 74, "failure", 740, gateTime)
	delivered := f.deliveredTask(t)
	h := f.screen(at(plus(time.Hour)))

	failure := byID(t, byID(t, page(t, h, "/ui/tasks/"+id(74), http.StatusOK), "live"), "gate")
	shows(t, visible(failure), "failure", example[contract.GateRecord](t, "gate.failure").Question)
	deadline := detailOf(t, f, plus(time.Hour), contract.UUID(id(74)))["gates"].([]any)[0].(object)["deadline"].(string)
	wantShortTime(t, failure, deadline, instant(plus(time.Hour)))

	body := page(t, h, "/ui/tasks/"+id(72), http.StatusOK)
	gate := byID(t, byID(t, body, "live"), "gate")
	decision := example[contract.GateRecord](t, "gate.decision")
	shows(t, visible(gate), "decision", decision.Question)

	options := withClass(gate, "option")
	want(t, len(options), len(decision.Options))
	for i, o := range decision.Options {
		el := options[i]
		shows(t, visible(el), string(o.Label))
		codes := named(el, "code")
		if len(codes) != 1 || visible(codes[0]) != answerLine(gateID, o.ID) {
			t.Errorf("option %s: copyable lines %q, want exactly %q", o.ID, codes, answerLine(gateID, o.ID))
		}
		recommended := o.ID == decision.DefaultOption
		if startOf(t, el).hasClass("recommended") != recommended || strings.Contains(visible(el), "recommended") != recommended {
			t.Errorf("option %s: want it marked recommended (class and word) exactly when it is the default %s: %s",
				o.ID, decision.DefaultOption, el)
		}
	}
	hides(t, page(t, h, "/ui/tasks/"+string(delivered), http.StatusOK), "faro gate answer")
}

// tailLines are the lines of the one <pre> in markup, as text.
func tailLines(t *testing.T, markup string) []string {
	t.Helper()
	pres := named(markup, "pre")
	if len(pres) != 1 {
		t.Fatalf("%d <pre> elements, want 1, in\n%s", len(pres), markup)
	}
	var b strings.Builder
	inTag := false
	for _, r := range pres[0] {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Split(strings.Trim(html.UnescapeString(b.String()), "\n"), "\n")
}

// TestUITaskShowsLastFailedCheckLogTail pins AC-1's log: the newest failed
// check's log tail, its last 60 lines at most, in one <pre> as text, also
// while the task loops back to implement without a gate; a task whose
// checks never failed shows none.
func TestUITaskShowsLastFailedCheckLogTail(t *testing.T) {
	f := pipelineFixture(t)
	var long []string
	for i := 1; i <= 100; i++ {
		long = append(long, "check line "+strconv.Itoa(1000 + i)[1:])
	}
	long[99] += " " + hostile
	f.devTask(t, 75, "running",
		devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "done", end: time.Minute},
		devRun{stage: "check", attempt: 1, state: "succeeded", outcome: "failed", start: time.Minute, end: 2 * time.Minute,
			log: "first failure line\n"},
		devRun{stage: "implement", attempt: 2, state: "succeeded", outcome: "done", start: 2 * time.Minute, end: 3 * time.Minute},
		devRun{stage: "check", attempt: 2, state: "succeeded", outcome: "failed", start: 3 * time.Minute, end: 4 * time.Minute,
			log: strings.Join(long, "\n") + "\n"},
		devRun{stage: "implement", attempt: 3, state: "running", start: 4 * time.Minute, live: true})
	delivered := f.deliveredTask(t)
	h := f.screen(at(plus(5 * time.Minute)))

	body := page(t, h, "/ui/tasks/"+id(75), http.StatusOK)
	lines := tailLines(t, byID(t, byID(t, body, "live"), "log"))
	if len(lines) > 60 {
		t.Errorf("the log shows %d lines, want at most 60", len(lines))
	}
	want(t, lines[len(lines)-1], long[99])
	shows(t, strings.Join(lines, "\n"), "check line 041")
	hides(t, strings.Join(lines, "\n"), "check line 040", "first failure line")
	want(t, len(named(page(t, h, "/ui/tasks/"+string(delivered), http.StatusOK), "pre")), 0)
}

// TestUITaskShowsWhichCheckPassedTheLandedTree pins task 124767's AC-2 for the reader: a landing without a merged check
// names the tree it landed and the check run that passed exactly it; a task that landed nothing says neither.
func TestUITaskShowsWhichCheckPassedTheLandedTree(t *testing.T) {
	f := pipelineFixture(t)
	const tree = "89abcdef0123456789abcdef0123456789abcdef"
	f.devTask(t, 77, "running",
		devRun{stage: "implement", attempt: 1, state: "succeeded", outcome: "done", end: time.Minute},
		devRun{stage: "check", attempt: 1, state: "succeeded", outcome: "failed", start: time.Minute, end: 2 * time.Minute},
		devRun{stage: "implement", attempt: 2, state: "succeeded", outcome: "done", start: 2 * time.Minute, end: 3 * time.Minute},
		devRun{stage: "check", attempt: 2, state: "succeeded", outcome: "passed", start: 3 * time.Minute, end: 4 * time.Minute})
	f.seedRun(t, runSeed{n: 779, task: 77, attempt: 1, stage: "integrate", state: "succeeded", started: plus(4 * time.Minute),
		ended: plus(5 * time.Minute)})
	result := example[object](t, "result.integrate-batch")
	result["status"], result["checked_by"] = "landed", id(773)
	write(t, f.db, "UPDATE stage_runs SET result_json=?, result_schema='faro/result.integrate.v5', routing_key='landed', tree_sha=? WHERE id=?",
		encoded(t, result), tree, id(779))
	delivered := f.deliveredTask(t)
	h := f.screen(at(plus(8 * time.Minute)))

	live := byID(t, page(t, h, "/ui/tasks/"+id(77), http.StatusOK), "live")
	shows(t, live, tree)
	shows(t, visible(live), "landed tree "+tree[:7], "checked by check #2")
	hides(t, visible(byID(t, page(t, h, "/ui/tasks/"+string(delivered), http.StatusOK), "live")), "landed tree", "checked by")
}

// TestUITaskHistoryIsSortableInTheLiveRegion pins AC-3: the history is a
// sortable table inside the page's live region, one row per run in the
// read's order, its fragment byte for byte the page's region; its headers
// take focus and name a key and type, and every cell has a value to sort on,
// "—" and an unstarted run sorting as empty.
func TestUITaskHistoryIsSortableInTheLiveRegion(t *testing.T) {
	f := pipelineFixture(t)
	loop := f.loopTask(t)
	now := plus(loopNow)
	h := f.screen(at(now))
	path := "/ui/tasks/" + string(loop)
	body := page(t, h, path, http.StatusOK)
	live := byID(t, body, "live")
	shows(t, byID(t, live, "history"), `id="history-table"`)
	want(t, strings.TrimSpace(page(t, h, path+"/live", http.StatusOK)), live)

	s := tableOf(t, body, "history-table")
	want(t, encoded(t, s.keys), encoded(t, []string{"stage", "attempt", "verdict", "runner", "started", "duration", "cost"}))
	for i, key := range s.keys {
		if s.heads[i].attrs["tabindex"] != "0" {
			t.Errorf("history column %s takes no keyboard focus", key)
		}
		wantType := "text"
		if key == "attempt" || key == "duration" || key == "cost" {
			wantType = "num"
		}
		want(t, s.types[i], wantType)
	}
	timeline := list(t, detailOf(t, f, now, loop)["timeline"])
	want(t, len(s.rows), len(timeline))
	for r, cells := range s.rows {
		want(t, len(cells), len(s.keys))
		for i := range cells {
			s.sortsOn(t, "history-table", r, i)
		}
		row := timeline[r].(object)
		sameDecimal(t, cells[s.column(t, "attempt")].attrs["data-v"], strconv.Itoa(integer(t, row["attempt"])))
		started, err := time.Parse(time.RFC3339Nano, html.UnescapeString(cells[s.column(t, "started")].attrs["data-v"]))
		if err != nil || !started.Equal(instant(row["started_at"].(string))) {
			t.Errorf("row %d sorts its start by %q, want the run's started_at %s", r, cells[s.column(t, "started")].attrs["data-v"], row["started_at"])
		}
		wantShortTime(t, s.cells[r][s.column(t, "started")], row["started_at"].(string), instant(now))
	}
	sameDecimal(t, s.rows[0][s.column(t, "cost")].attrs["data-v"], "0.1")
	want(t, visible(s.cells[1][s.column(t, "cost")]), "—")
	want(t, s.rows[1][s.column(t, "cost")].attrs["data-v"], "")
	dashesSortEmpty(t, body, "history-table")
}

// TestUITaskPageReadsOnceAndFitsAPhone pins AC-3's limits: a task page and
// its fragment make exactly the task's own read whatever its number of runs;
// the page declares a device-width viewport, and the log scrolls inside a
// bounded box.
func TestUITaskPageReadsOnceAndFitsAPhone(t *testing.T) {
	f := pipelineFixture(t)
	loop := f.loopTask(t)
	f.task(t, f.db, 76, "running", "execute", "p2", nil, f.types["research"].Ref)
	for i := 1; i <= 40; i++ {
		f.seedRun(t, runSeed{n: 7600 + i, task: 76, attempt: i, stage: "execute", state: "failed", failure: "transient",
			runningS: 5, ended: epoch, invs: costs("0.01")})
	}
	for _, task := range []contract.UUID{loop, contract.UUID(id(76))} {
		for _, path := range []string{"/ui/tasks/" + string(task), "/ui/tasks/" + string(task) + "/live"} {
			log := &readLog{next: f.reads(at(plus(loopNow)))}
			page(t, ui.New(log), path, http.StatusOK)
			want(t, encoded(t, log.take()), encoded(t, []string{"/v1/tasks/" + string(task)}))
		}
	}
	body := page(t, f.screen(at(plus(loopNow))), "/ui/tasks/"+string(loop), http.StatusOK)
	viewport := false
	for _, k := range tokens(body) {
		if !k.closing && k.name == "meta" && k.attrs["name"] == "viewport" && strings.Contains(k.attrs["content"], "width=device-width") {
			viewport = true
		}
	}
	if !viewport {
		t.Error("the task page declares no device-width viewport")
	}
	css := get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String()
	if !scrollsBounded(css, "pre") {
		t.Error("the stylesheet gives <pre> no bounded, scrolling box (max-height and overflow)")
	}
}

// scrollsBounded reports whether a rule of css whose selector names the
// element sets both a max-height and an overflow.
func scrollsBounded(css, element string) bool {
	for rest := css; ; {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			return false
		}
		closing := strings.IndexByte(rest[open:], '}')
		if closing < 0 {
			return false
		}
		selector, body := rest[:open], rest[open+1:open+closing]
		rest = rest[open+closing+1:]
		if at := strings.LastIndexByte(selector, '}'); at >= 0 {
			selector = selector[at+1:]
		}
		names := strings.FieldsFunc(selector, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
		})
		if slices.Contains(names, element) && strings.Contains(body, "max-height") && strings.Contains(body, "overflow") {
			return true
		}
	}
}
