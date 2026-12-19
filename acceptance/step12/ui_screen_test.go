package step12_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// readLog is a /v1 handler that records every read it passes through.
type readLog struct {
	next  http.Handler
	mu    sync.Mutex
	reads []string
}

func (l *readLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	l.reads = append(l.reads, r.URL.RequestURI())
	l.mu.Unlock()
	l.next.ServeHTTP(w, r)
}

// take returns the reads seen since the last take.
func (l *readLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.reads
	l.reads = nil
	return out
}

// closeAt ends task n at ts with an outcome and a delivery ref (nil for none).
func (f *fixture) closeAt(t *testing.T, n int, state, code string, ref any, ts string) {
	t.Helper()
	outcome := object{"code": code, "delivery_ref": ref, "gate_id": nil}
	write(t, f.db, "UPDATE tasks SET state=?, outcome_code=?, outcome_json=?, closed_at=?, updated_at=? WHERE id=?",
		state, code, encoded(t, outcome), ts, ts, id(n))
}

// runningRoute seeds task n running research with one routed running run
// n*10, started at epoch, spending invs so far.
func (f *fixture) runningRoute(t *testing.T, n int, invs ...invSeed) {
	t.Helper()
	f.task(t, f.db, n, "running", "execute", "p2", nil, f.types["research"].Ref)
	f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch, invs: invs})
}

// TestUIScreenReadCountIsConstant pins AC-1: the screen and its fragment
// make the same handful of list reads over 0 and over 40 tasks, never a
// task's own read; a task page and its fragment read that task once.
func TestUIScreenReadCountIsConstant(t *testing.T) {
	count := func(f *fixture, path string) []string {
		log := &readLog{next: f.reads(at(minute))}
		page(t, ui.New(log), path, http.StatusOK)
		return log.take()
	}
	empty := pipelineFixture(t)
	full := pipelineFixture(t)
	full.population(t, 20, 40, false)
	full.retrying(t, 19)
	full.runningRoute(t, 18, costs("0.5")...)
	for _, path := range []string{"/ui/", "/ui/live"} {
		few, many := count(empty, path), count(full, path)
		if len(few) != len(many) || len(many) == 0 {
			t.Errorf("GET %s reads %d times over 0 tasks and %d over 40, want the same, not none:\n%q\n%q", path, len(few), len(many), few, many)
		}
		for _, r := range many {
			if strings.HasPrefix(r, "/v1/tasks/") {
				t.Errorf("GET %s reads one task: %s", path, r)
			}
		}
	}
	for _, path := range []string{"/ui/tasks/" + id(19), "/ui/tasks/" + id(19) + "/live"} {
		want(t, encoded(t, count(full, path)), encoded(t, []string{"/v1/tasks/" + id(19)}))
	}
}

// TestUINowShowsRunningRetryingStartingAndGated pins AC-2: Now holds the
// running and blocked tasks, the ones waiting on the owner first, each with
// one status phrase, its route and cost, a gate's question; queued and
// closed tasks are elsewhere. While a check or delivery runs, the lane keeps
// the task's total: only an agent run's spend replaces it.
func TestUINowShowsRunningRetryingStartingAndGated(t *testing.T) {
	t.Run("phrases", func(t *testing.T) {
		f := pipelineFixture(t)
		f.runningRoute(t, 20, costs("0.25", "0.15")...)
		f.seedTask(t, 21, "dev.repo-lite", "running",
			stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"},
			stage{id: "implement", kind: "execute", attempt: 2, state: "waiting"})
		f.seedTask(t, 22, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
		f.openGate(t, 22, "decision", 220, nil)
		f.seedTask(t, 23, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
		f.openGate(t, 23, "failure", 230, gateTime)
		f.seedTask(t, 24, "dev.repo-lite", "running", stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"})
		f.seedTask(t, 25, "research", "queued")
		f.seedTask(t, 26, "research", "done", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
		f.closeTask(t, 26, "done", "delivered", nil)
		write(t, f.db, "UPDATE gates SET question='Which host serves the notes?' WHERE task_id=?", id(22))

		now := byID(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "now")
		want(t, len(tableOf(t, now, "now-table").rows), 5)
		hides(t, now, taskLink(25), taskLink(26))
		before(t, now, taskLink(22), taskLink(20))
		before(t, now, taskLink(23), taskLink(20))
		before(t, now, taskLink(22), taskLink(21))
		before(t, now, taskLink(23), taskLink(24))

		running := laneWith(t, now, taskLink(20))
		shows(t, visible(running), "execute running", "pinned-model", "high", "primary-account", "$0.40", "research")
		retry := laneWith(t, now, taskLink(21))
		shows(t, visible(retry), "retry", "attempt 2 after limit", "dev.repo-lite")
		shows(t, strings.Join(titles(retry), "\n"), minute)
		decision := laneWith(t, now, taskLink(22))
		want(t, startOf(t, decision).hasClass("gated"), true)
		shows(t, visible(decision), "waiting on you", "decision")
		shows(t, decision, "Which host serves the notes?")
		failure := laneWith(t, now, taskLink(23))
		want(t, startOf(t, failure).hasClass("gated"), true)
		shows(t, visible(failure), "failed", "transient", "waiting on you")
		shows(t, visible(laneWith(t, now, taskLink(24))), "between stages")
		for _, n := range []int{20, 21, 24} {
			want(t, startOf(t, laneWith(t, now, taskLink(n))).hasClass("gated"), false)
		}
	})
	t.Run("starting", func(t *testing.T) {
		cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
		f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
		task, _, _ := waitingRun(t, f, brokertest.NewFake("waiting"), "ui-broker-waiting")
		now := byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "now")
		shows(t, visible(laneWith(t, now, `href="tasks/`+string(task)+`"`)), "starting", "waiting for host capacity")

		lost := brokertest.NewFake("held")
		lost.LoseFirstReply = true
		f2 := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
		e := f2.brokerEngine(at(epoch), lost)
		task2 := submit(t, f2.writes(e), "ui-broker-unavailable")
		must(t, e.Schedule(t.Context()))
		_, cmd, _ := claimedJob(t, f2, task2)
		_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
		must(t, err)
		_ = e.ReconcileCapacity(t.Context())
		now2 := byID(t, page(t, f2.screen(at(minute)), "/ui/", http.StatusOK), "now")
		shows(t, visible(laneWith(t, now2, `href="tasks/`+string(task2)+`"`)), "no answer from host broker")
	})
	t.Run("contention", nowUnderContention)
	t.Run("non-agent stages", func(t *testing.T) {
		f := pipelineFixture(t)
		f.seedTask(t, 40, "dev.repo-lite", "running",
			stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded", invs: costs("0.4")},
			stage{id: "check", kind: "check", attempt: 1, state: "running"})
		f.seedTask(t, 41, "dev.repo-lite", "running",
			stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded", invs: costs("0.1")},
			stage{id: "check", kind: "check", attempt: 1, state: "succeeded"},
			stage{id: "deliver", kind: "deliver", attempt: 1, state: "running"})
		now := byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "now")
		shows(t, visible(laneWith(t, now, taskLink(40))), "check running", "$0.40")
		shows(t, visible(laneWith(t, now, taskLink(41))), "deliver running", "$0.10")
	})
}

// nowUnderContention shows the agent slot and repo lease waits of waiting
// runs: the first wait on the lane, every wait in a title.
func nowUnderContention(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots = 3
	f.cfg.Routing.Accounts[0].MaxConcurrent = 2
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	for _, n := range []int{12, 13, 16} {
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: 100 + n, task: n, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch})
	}
	f.waiting(t, f.db, 14, "vault", "p2")
	f.waiting(t, f.db, 15, "vault", "p2")
	admit := contract.EventPayloadStageRunAdmitted{
		RepoLease: &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"},
	}
	event := write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,payload_json)
		VALUES(?,?,'stage_run.admitted',?,?,'system','engine',?)`, id(3000), epoch, id(14), id(214), encoded(t, admit))
	seq, err := event.LastInsertId()
	must(t, err)
	write(t, f.db, `UPDATE stage_runs SET state='starting', repo_lease_repo_id='second-brain',
		repo_lease_fencing_token=? WHERE id=?`, seq, id(214))
	body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	now := byID(t, body, "now")
	shows(t, visible(laneWith(t, now, taskLink(14))), "deliver starting")
	shows(t, visible(laneWith(t, now, taskLink(15))), "repo held")
	retry := laneWith(t, now, taskLink(11))
	shows(t, visible(retry), "all slots busy (3 runs)")
	hides(t, visible(retry), "account busy")
	if !slices.ContainsFunc(titles(retry), func(s string) bool {
		return strings.Contains(s, "all slots busy (3 runs)") && strings.Contains(s, "account busy (3 runs)")
	}) {
		t.Errorf("no title of the lane holds both waits: %q\n%s", titles(retry), retry)
	}
	queued := rowWith(t, byID(t, body, "queue"), taskLink(10))
	shows(t, visible(queued), "all slots busy (3 runs)")
}

// TestUINodeStatePerCondition pins AC-3: each node's circle is the first
// match of gate, failure gate, running, waiting for resources (a waiting or
// starting run: no lease granted yet), waiting to retry (a waiting run after
// a failed attempt), succeeded, failed, skipped and pending, in pipeline
// order, in Now and Recent; titles name the stage and a later attempt; a Now
// lane labels its circles with their stages in order; the legend shows every
// state, each named in words (task 28898: 'wait' is waiting for resources).
func TestUINodeStatePerCondition(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 30, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	f.openGate(t, 30, "decision", 300, nil)
	f.seedTask(t, 31, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
	f.openGate(t, 31, "failure", 310, gateTime)
	f.seedTask(t, 32, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "running"})
	f.seedTask(t, 33, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"},
		stage{id: "implement", kind: "execute", attempt: 2, state: "waiting"})
	f.seedTask(t, 34, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "stopping"})
	f.seedTask(t, 35, "dev.repo-lite", "running", stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"})
	f.seedTask(t, 36, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "waiting"})
	f.seedTask(t, 37, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "starting"})
	f.seedTask(t, 40, "dev.repo-lite", "cancelled",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "failed", failure: "transient"})
	f.closeTask(t, 40, "cancelled", "cancelled", nil)
	f.seedTask(t, 41, "research", "cancelled", stage{id: "execute", kind: "execute", attempt: 1, state: "stopped"})
	f.closeTask(t, 41, "cancelled", "cancelled", nil)
	f.seedTask(t, 42, "research", "cancelled")
	f.closeTask(t, 42, "cancelled", "cancelled", nil)
	f.seedTask(t, 43, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeTask(t, 43, "done", "delivered", nil)

	body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	now, recent := byID(t, body, "now"), byID(t, body, "recent")
	for _, c := range []struct {
		n      int
		block  string
		states []string
	}{
		{30, now, []string{"gate", "pending"}},
		{31, now, []string{"gatefail", "pending"}},
		{32, now, []string{"done", "run", "pending"}},
		{33, now, []string{"retry", "pending", "pending"}},
		{34, now, []string{"done", "run", "pending"}},
		{35, now, []string{"fail", "pending", "pending"}},
		{36, now, []string{"done", "wait", "pending"}},
		{37, now, []string{"done", "wait", "pending"}},
		{40, recent, []string{"done", "fail", "skip"}},
		{41, recent, []string{"skip", "skip"}},
		{42, recent, []string{"skip", "skip"}},
		{43, recent, []string{"done", "done"}},
	} {
		item := laneOrRow(t, c.block, taskLink(c.n))
		if got := nodeStates(item); !slices.Equal(got, c.states) {
			t.Errorf("task %d: circles %q, want %q", c.n, got, c.states)
		}
	}
	devStages := []string{"implement", "check", "deliver"}
	for i, title := range nodeTitles(laneOrRow(t, now, taskLink(33))) {
		if !strings.HasPrefix(title, devStages[i]) {
			t.Errorf("circle %d of task 33 is titled %q, not after its stage %s", i, title, devStages[i])
		}
		if i == 0 && !strings.Contains(title, "attempt 2") {
			t.Errorf("the retried circle's title %q does not name attempt 2", title)
		}
	}
	lane := visible(laneOrRow(t, now, taskLink(33)))
	before(t, lane, devStages...)
	legend := nodeStates(byID(t, body, "legend"))
	for _, state := range []string{"gate", "gatefail", "run", "wait", "retry", "done", "fail", "skip", "pending"} {
		if !slices.Contains(legend, state) {
			t.Errorf("the legend lacks %s: %q", state, legend)
		}
	}
	shows(t, visible(byID(t, body, "legend")), "pending", "running", "waiting for resources", "retry", "done",
		"waiting on you", "failed", "skipped")
}

// laneOrRow is the table row of block holding text: Now, Queue and Recent
// are all tables.
func laneOrRow(t *testing.T, block, text string) string {
	t.Helper()
	return rowWith(t, block, text)
}

// TestUIQueueShowsPositionAndFirstWait pins AC-4: Queue lists queued tasks
// in scheduling order with their position, class, tier and repo, how long
// each has waited since submission (sorting by that instant), the first wait
// on the row and every wait in its title; each block is headed, and empty
// blocks say so.
func TestUIQueueShowsPositionAndFirstWait(t *testing.T) {
	t.Run("paused", func(t *testing.T) {
		queue := byID(t, page(t, queueFixture(t).screen(at(epoch)), "/ui/", http.StatusOK), "queue")
		want(t, len(named(queue, "tr"))-1, 3)
		before(t, queue, taskLink(11), taskLink(10), taskLink(12))
		hides(t, queue, taskLink(13), taskLink(14))
		for pos, n := range []int{11, 10, 12} {
			row := rowWith(t, queue, taskLink(n))
			cells := named(row, "td")
			want(t, visible(cells[tableOf(t, queue, "queue-table").column(t, "pos")]), strconv.Itoa(pos+1))
			shows(t, visible(row), "p"+strconv.Itoa(map[int]int{11: 1, 10: 2, 12: 3}[n]), "S", "hostres", "paused")
			shows(t, strings.Join(titles(row), "\n"), "paused")
		}
	})
	t.Run("priority", func(t *testing.T) {
		f := setup(t)
		f.cfg.Limits.AgentSlots = 1
		f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
		f.task(t, f.db, 11, "queued", "", "p2", nil, f.decl.Ref)
		queue := byID(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "queue")
		shows(t, visible(rowWith(t, queue, taskLink(11))), "#2 in queue")
	})
	t.Run("waited", func(t *testing.T) {
		body := page(t, queueFixture(t).screen(at(plus(2*time.Hour))), "/ui/", http.StatusOK)
		s := tableOf(t, body, "queue-table")
		row := named(rowWith(t, byID(t, body, "queue"), taskLink(10)), "td")
		waiting := row[s.column(t, "waiting")]
		shows(t, visible(waiting), "2h")
		hides(t, visible(waiting), "paused")
		since, err := time.Parse(time.RFC3339Nano, startOf(t, waiting).attrs["data-v"])
		if err != nil || !since.Equal(instant(epoch)) {
			t.Errorf("waiting sorts by %q, want the submission instant %s", startOf(t, waiting).attrs["data-v"], epoch)
		}
		shows(t, visible(row[s.column(t, "why")]), "paused")
	})
	t.Run("empty", func(t *testing.T) {
		body := page(t, setup(t).screen(at(epoch)), "/ui/", http.StatusOK)
		shows(t, visible(byID(t, body, "now")), "Nothing running and nothing waiting on you.")
		shows(t, visible(byID(t, body, "queue")), "Queue is empty.")
		shows(t, visible(byID(t, body, "recent")), "No finished tasks yet.")
		shows(t, visible(byID(t, body, "health")), "aaaaaaaa")
		for _, block := range []string{"now", "queue", "recent"} {
			if headings := named(byID(t, body, block), "h2"); len(headings) != 1 || visible(headings[0]) == "" {
				t.Errorf("block %s has headings %q, want one with text", block, headings)
			}
		}
	})
}

// TestUIRecentShowsOutcomeRefDurationCost pins AC-5: Recent lists done and
// cancelled tasks only, newest closed first and at most 20, each with its
// outcome (a cancel after a failure naming the stage and class), its
// delivery ref in short form with the full ref in a title, its duration and
// its cost.
func TestUIRecentShowsOutcomeRefDurationCost(t *testing.T) {
	f := pipelineFixture(t)
	f.seedTask(t, 30, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", runningS: 40, invs: costs("0.25", "0.05")},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	note := noteRefOf(t, f, 30, "research", "2026-11-26-hostres-leases", "a81b0e44c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6")
	f.closeAt(t, 30, "done", "delivered", note, plus(10*time.Minute))
	f.seedTask(t, 31, "dev.repo-lite", "done",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	branch := branchRefOf(t, f, 31, strings.Repeat("b", 40))
	f.closeAt(t, 31, "done", "checked", branch, plus(20*time.Minute))
	f.seedTask(t, 32, "dev.repo-lite", "cancelled",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "failed", failure: "transient"})
	f.closeAt(t, 32, "cancelled", "cancelled", nil, plus(30*time.Minute))
	f.seedTask(t, 33, "research", "cancelled", stage{id: "execute", kind: "execute", attempt: 1, state: "stopped"})
	f.closeAt(t, 33, "cancelled", "cancelled", nil, plus(5*time.Minute))
	f.runningRoute(t, 34)
	f.seedTask(t, 35, "research", "queued")
	f.seedTask(t, 36, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
	f.openGate(t, 36, "failure", 360, nil)

	recent := byID(t, page(t, f.screen(at(plus(2*time.Hour))), "/ui/", http.StatusOK), "recent")
	want(t, len(named(recent, "tr"))-1, 4)
	before(t, recent, taskLink(32), taskLink(31), taskLink(30), taskLink(33))
	hides(t, recent, taskLink(34), taskLink(35), taskLink(36))

	delivered := rowWith(t, recent, taskLink(30))
	text := visible(delivered)
	shows(t, text, "delivered", "note #"+strconv.Itoa(seqOf(t, f, 30)), "a81b0e44", "10m", "$0.30")
	hides(t, text, "a81b0e44c", "research/", "hostres-leases", ".md")
	shows(t, strings.Join(titles(delivered), "\n"), note)
	checkedRow := rowWith(t, recent, taskLink(31))
	checked := visible(checkedRow)
	shows(t, checked, "checked", "faro/"+strconv.Itoa(seqOf(t, f, 31)), "bbbbbbbb", "20m")
	hides(t, checked, "refs/heads", branchOf(t, f, 31), strings.Repeat("b", 9))
	shows(t, strings.Join(titles(checkedRow), "\n"), branch)
	shows(t, visible(rowWith(t, recent, taskLink(32))), "cancelled", "check", "transient")
	stopped := visible(rowWith(t, recent, taskLink(33)))
	shows(t, stopped, "cancelled")
	hides(t, stopped, "failed", "transient")

	t.Run("at most 20", func(t *testing.T) {
		f := pipelineFixture(t)
		for i := range 23 {
			n := 100 + i
			f.seedTask(t, n, "research", "done", stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
			f.closeAt(t, n, "done", "delivered", nil, plus(time.Duration(i+1)*time.Minute))
		}
		recent := byID(t, page(t, f.screen(at(plus(time.Hour))), "/ui/", http.StatusOK), "recent")
		want(t, len(named(recent, "tr"))-1, 20)
		before(t, recent, taskLink(122), taskLink(121), taskLink(103))
		hides(t, recent, taskLink(100), taskLink(101), taskLink(102))
	})
}

// TestUINullCostIsDashNotZero pins AC-6: a cost the read API reports as
// null reads "—" in Now, Recent and the task page, never $0.00.
func TestUINullCostIsDashNotZero(t *testing.T) {
	f := pipelineFixture(t)
	f.runningRoute(t, 20, costs(nil)...)
	f.seedTask(t, 21, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient", invs: costs(nil)})
	f.openGate(t, 21, "failure", 210, nil)
	f.seedTask(t, 22, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", invs: costs(nil, nil)},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeTask(t, 22, "done", "delivered", nil)
	f.seedTask(t, 23, "research", "cancelled")
	f.closeTask(t, 23, "cancelled", "cancelled", nil)

	body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	for _, c := range []struct {
		block string
		n     int
	}{{"now", 20}, {"now", 21}, {"recent", 22}, {"recent", 23}} {
		text := visible(laneOrRow(t, byID(t, body, c.block), taskLink(c.n)))
		shows(t, text, "—")
		hides(t, text, "$0.00", "$0")
	}
	detail := page(t, f.screen(at(minute)), "/ui/tasks/"+id(22), http.StatusOK)
	for _, block := range []string{"history", "task"} {
		text := visible(byID(t, detail, block))
		shows(t, text, "—")
		hides(t, text, "$0")
	}
}

// widened answers the closed-task list reads with the unfiltered task list
// of the same limit: every task, open ones included, as a read taken during
// a transition could hold it.
type widened struct{ next http.Handler }

func (w widened) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if listOf("done", "cancelled")(r) {
		q := r.URL.Query()
		q.Del("state")
		r = r.Clone(r.Context())
		r.URL.RawQuery = q.Encode()
		r.RequestURI = r.URL.RequestURI()
	}
	w.next.ServeHTTP(rw, r)
}

// TestUITaskShownInOneBlockOnly pins AC-7: a task the reads report twice
// shows only in the first of Now, Queue and Recent that holds it.
func TestUITaskShownInOneBlockOnly(t *testing.T) {
	f := gatesFixture(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	body := page(t, ui.New(widened{next: f.reads(at(minute))}), "/ui/", http.StatusOK)
	home := map[int]string{10: "queue", 11: "now", 20: "now", 30: "now", 40: "recent", 60: "recent"}
	for n, block := range home {
		for _, name := range []string{"now", "queue", "recent"} {
			held := strings.Contains(byID(t, body, name), taskLink(n))
			if held != (name == block) {
				t.Errorf("task %d in %s: %v, want it only in %s", n, name, held, block)
			}
		}
	}
}

// countOf is the visible text of counter id.
func countOf(t *testing.T, body, id string) []string {
	t.Helper()
	return strings.Fields(visible(byID(t, byID(t, body, "counts"), id)))
}

// TestUICountsByState pins AC-8: the counter strip counts running tasks,
// tasks waiting on the owner, queued tasks, tasks cancelled after a failure
// in the last 24 h and the accounts' spend in the last 24 h. The busy agent
// slots are the header's alone (task 74008): "N of M agent slots busy",
// where only an execute run that is not waiting holds a slot; the strip
// repeats no slot count.
func TestUICountsByState(t *testing.T) {
	f := pipelineFixture(t)
	f.cfg.Limits.AgentSlots = 4
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 11, "research", "queued")
	f.runningRoute(t, 12)
	f.seedTask(t, 13, "dev.repo-lite", "running", stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"})
	f.seedTask(t, 14, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
	f.openGate(t, 14, "failure", 140, nil)
	f.seedTask(t, 15, "dev.repo-lite", "cancelled",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "failed", failure: "transient"})
	f.closeAt(t, 15, "cancelled", "cancelled", nil, plus(40*time.Hour))
	f.seedTask(t, 16, "research", "cancelled", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "auth"})
	f.closeAt(t, 16, "cancelled", "cancelled", nil, minute)
	f.seedTask(t, 17, "research", "cancelled", stage{id: "execute", kind: "execute", attempt: 1, state: "stopped"})
	f.closeAt(t, 17, "cancelled", "cancelled", nil, plus(40*time.Hour))
	f.seedTask(t, 18, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded", invs: costs("0.25", "1")},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeAt(t, 18, "done", "delivered", nil, plus(40*time.Hour))
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(40*time.Hour), id(180))
	// A check and a delivery run hold no agent slot.
	f.seedTask(t, 19, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "running"})
	f.seedTask(t, 20, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "check", kind: "check", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "running"})

	body := page(t, f.screen(at(plus(48*time.Hour))), "/ui/", http.StatusOK)
	for _, c := range []struct {
		id     string
		values []string
	}{
		{"count-running", []string{"4"}},
		{"count-gated", []string{"1"}},
		{"count-queued", []string{"2"}},
		{"count-failed", []string{"1"}},
		{"count-spend", []string{"$1.25"}},
	} {
		got := countOf(t, body, c.id)
		for _, v := range c.values {
			if !slices.Contains(got, v) {
				t.Errorf("%s reads %q, want it to show %s", c.id, got, v)
			}
		}
	}
	if strings.Contains(body, `id="count-slots"`) {
		t.Errorf("the counter strip still repeats the agent slots:\n%s", byID(t, body, "counts"))
	}
	shows(t, visible(byID(t, body, "health")), "1 of 4 agent slots busy")
}
