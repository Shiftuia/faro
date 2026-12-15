package step6_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/discord"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
)

// Task 15686. The Discord chat gets one digest a day at notify.discord.digest_at
// in notify.discord.timezone and the start and clear of no_runnable_account;
// nothing else. In December Asia/Jerusalem is UTC+2, so the 09:00 slot of
// 2026-12-13 is 07:00 UTC.
const slot = "2026-12-13T07:00:00.000000000Z"

// chatHook is a local stand-in for the Discord webhook: it keeps the content
// of every post, in order, and answers each with a message id.
type chatHook struct {
	server *httptest.Server
	mu     sync.Mutex
	posts  []string
}

func newChatHook(t *testing.T) *chatHook {
	t.Helper()
	h := &chatHook{}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		h.mu.Lock()
		h.posts = append(h.posts, body.Content)
		n := len(h.posts)
		h.mu.Unlock()
		_, _ = io.WriteString(w, `{"id":"`+strconv.Itoa(n)+`"}`)
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *chatHook) contents() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.posts...)
}

// discordRig is the writer and the notification dispatcher of one daemon over
// a fake clock, posting the chat through the real Discord adapter to a
// chatHook; start again is a restart over the same database.
type discordRig struct {
	f       *fixture
	now     time.Time
	hook    *chatHook
	webhook string
	agent   *recorder
	e       *engine.Engine
	n       *dispatch.Notifications
	devRepo contract.WorkTypeRef
	ids     int
}

// newDiscordRig configures the chat with the digest at 09:00 Asia/Jerusalem,
// 96 h to stuck and 30 min to the alert, as the defaults are, then edit; with
// agent, an agent sink taking every template beside it.
func newDiscordRig(t *testing.T, agent bool, edit func(*contract.Config)) *discordRig {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	cfg.Notify.PerKindMinIntervalS = 0
	cfg.Notify.Discord.DigestAt, cfg.Notify.Discord.Timezone = "09:00", "Asia/Jerusalem"
	cfg.Notify.Discord.StuckAfterH, cfg.Notify.Discord.NoAccountAfterMin = 96, 30
	r := &discordRig{hook: newChatHook(t), ids: 20000}
	if agent {
		cfg = withAgentSink(cfg)
		r.agent = &recorder{}
	}
	if edit != nil {
		edit(&cfg)
	}
	r.f = setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, r.f.db)
	r.webhook = filepath.Join(t.TempDir(), "discord-webhook")
	must(t, os.WriteFile(r.webhook, []byte(r.hook.server.URL+"/api/webhooks/1/digest-token\n"), 0600))
	must(t, r.f.db.QueryRowContext(t.Context(), "SELECT sha256, version FROM work_types WHERE name='dev.repo'").
		Scan(&r.devRepo.SHA256, &r.devRepo.Version))
	r.devRepo.Name = "dev.repo"
	r.now = instant(epoch)
	r.start(t)
	return r
}

// start builds a fresh writer and dispatcher over the database, as a daemon
// (re)start does, and runs the writer's startup.
func (r *discordRig) start(t *testing.T) {
	t.Helper()
	clock := func() time.Time { return r.now }
	r.e = engine.New(r.f.db, r.f.cfg, suiteRoles(), clock, nil)
	must(t, r.e.Startup(t.Context()))
	chat, err := discord.New(r.webhook, 10*time.Second)
	must(t, err)
	sinks := dispatch.Sinks{Chat: chat}
	if r.agent != nil {
		sinks.Agent = r.agent
	}
	r.n = dispatch.NewNotifications(r.f.db, r.e, sinks, r.f.cfg, clock)
}

// pass runs the dispatcher at the instant at, twice, so that what one pass
// queues the next sends.
func (r *discordRig) pass(t *testing.T, at string) {
	t.Helper()
	r.now = instant(at)
	must(t, r.n.Once(t.Context()))
	must(t, r.n.Once(t.Context()))
}

func (r *discordRig) next() string {
	r.ids++
	return id(r.ids)
}

// run is one stage run as a seeded task holds it: its stage, attempt, state,
// creation and end, the routing key a succeeded run took, the class a failed
// one ended with (transient when empty), and the cost of the one invocation
// that ended with it, if any.
type run struct {
	stage, state, created, ended, routing, failure, cost string
	attempt                                              int
}

var stageKinds = map[string]string{"write_tests": "execute", "implement": "execute", "review": "execute",
	"check": "check", "deliver": "deliver", "integrate": "integrate"}

// task seeds dev.repo task n as the writer leaves it: state and current stage,
// enqueued at enqueued, ended with outcome at closed when outcome is set, with
// its runs in order; it returns the task's seq.
func (r *discordRig) task(t *testing.T, n int, state, stage, enqueued, outcome, closed string, runs ...run) int64 {
	t.Helper()
	f := r.f
	var spec map[string]any
	must(t, json.Unmarshal([]byte(encoded(t, example[contract.TaskSpec](t, "task-spec.research"))), &spec))
	spec["idempotency_key"], spec["work_type"], spec["title"] = id(n), "dev.repo", fmt.Sprintf("Digest fixture task %d", n)
	raw := encoded(t, spec)
	res := write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,actor_kind,actor_id,idempotency_key,payload_json)
 VALUES(?,?,'task.submitted',?,'human','reviewer',?,?)`, id(n+1000), epoch, id(n), id(n),
		encoded(t, map[string]any{"spec": spec, "work_type": r.devRepo, "submit_sha256": digest(raw)}))
	seq, err := res.LastInsertId()
	must(t, err)
	var code, outcomeJSON, closedAt any
	if outcome != "" {
		write(t, f.db, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'fixture', 1) ON CONFLICT DO NOTHING", outcome)
		code, closedAt = outcome, closed
		outcomeJSON = encoded(t, map[string]any{"code": outcome, "delivery_ref": nil, "gate_id": nil})
	}
	write(t, f.db, `INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,spec_json,title,
 work_type_sha256,priority_class,tier,primary_repo,state,outcome_code,outcome_json,current_stage,enqueued_at,enqueue_seq,
 created_at,updated_at,closed_at) VALUES(?,?,'human','reviewer',?,?,?,?,?,'p2','S','hostres',?,?,?,NULLIF(?,''),?,?,?,?,?)`,
		id(n), seq, id(n), digest(raw), raw, spec["title"], r.devRepo.SHA256, state, code, outcomeJSON, stage,
		enqueued, seq, epoch, epoch, closedAt)
	for _, ru := range runs {
		r.stageRun(t, n, ru)
	}
	return seq
}

// stageRun seeds one run of task n, with its stage_run.created event at its
// creation and, for a cost, one invocation that ended with the run.
func (r *discordRig) stageRun(t *testing.T, n int, ru run) {
	t.Helper()
	db := r.f.db
	runID, createdID := r.next(), r.next()
	if ru.attempt == 0 {
		ru.attempt = 1
	}
	res := write(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`, createdID, ru.created, id(n), runID, id(n+1000),
		encoded(t, contract.EventPayloadStageRunCreated{Stage: contract.Key(ru.stage), Kind: contract.StageKind(stageKinds[ru.stage]), Attempt: ru.attempt}))
	createdSeq, err := res.LastInsertId()
	must(t, err)
	var ended, failure, schema, result, routing, stop, retry any
	if ru.ended != "" {
		ended = ru.ended
	}
	switch ru.state {
	case "failed":
		failure = ru.failure
		if ru.failure == "" {
			failure = "transient"
		}
	case "succeeded":
		schema = scalar[string](t, r.f.db, "SELECT schema_id FROM result_routing_keys WHERE key=? ORDER BY schema_id LIMIT 1", ru.routing)
		result, routing = "{}", ru.routing
	case "stopped":
		stop = "cancel"
	case "waiting":
		retry = slot
	}
	write(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,
 result_schema,result_json,routing_key,stop_cause,retry_after) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		runID, id(n), ru.stage, stageKinds[ru.stage], ru.attempt, createdSeq, ru.state, ru.created, ended, failure,
		schema, result, routing, stop, retry)
	if ru.cost != "" {
		zero := strings.Repeat("0", 64)
		write(t, db, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,input_tokens,output_tokens,
 cache_read_tokens,cache_write_tokens,cost_usd,usage_partial,stdout_sha256,stdout_bytes,stderr_sha256,stderr_bytes,event_id)
 VALUES(?,1,'initial',?,?,1,0,0,0,0,?,0,?,0,?,0,?)`, runID, ru.created, ru.ended, ru.cost, zero, zero, createdID)
	}
}

// gate opens a failure gate on task n's newest run at opened.
func (r *discordRig) gate(t *testing.T, n int, opened string) {
	t.Helper()
	db := r.f.db
	g := example[contract.GateRecord](t, "gate.failure")
	runID := scalar[string](t, db, "SELECT id FROM stage_runs WHERE task_id=? ORDER BY created_seq DESC LIMIT 1", id(n))
	gateID, eventID := r.next(), r.next()
	actors := []string{r.f.cfg.Clients[0].Actor.ID}
	g.Context.StageRunID = (*contract.UUID)(&runID)
	payload := map[string]any{"gate_id": gateID, "kind": g.Kind, "options": g.Options, "context": g.Context,
		"allowed_actors": actors, "deadline": nil, "default_option": g.DefaultOption, "question": g.Question}
	write(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, eventID, opened, id(n), runID, id(n+1000), encoded(t, payload))
	write(t, db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,
 allowed_actors_json,context_json,opened_event_id,opened_at) VALUES(?,?,?,?,'open',?,?,?,NULL,?,?,?,?)`,
		gateID, id(n), runID, g.Kind, g.Question, encoded(t, g.Options), g.DefaultOption, encoded(t, actors),
		encoded(t, g.Context), eventID, opened)
}

func ts(s string) string { return s + ":00.000000000Z" }

// The digest at the slot counts the tasks that ended in the 24 hours before
// it by outcome (landed, cancelled, and the ends that fell short of landing,
// failed or exhausted, by the stage they ended at), sums the cost of the
// invocations that ended in them to whole dollars, and lists the tasks whose
// current stage, open gate or queued state has lasted more than 96 hours, by
// stage or state, each with its count and up to three task numbers; a stage
// counts from the task's latest entry into it, a backlog task is never stuck,
// and with no quota data there is no accounts line.
func TestDigestReportsTheLast24Hours(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	// Ended inside the window (07:00 UTC on 2026-12-12 to the slot).
	r.task(t, 1, "done", "integrate", ts("2026-12-12T08:00"), "landed", ts("2026-12-12T10:00"),
		run{stage: "integrate", state: "succeeded", routing: "landed", created: ts("2026-12-12T09:00"), ended: ts("2026-12-12T10:00"), cost: "12.30"})
	r.task(t, 2, "done", "integrate", ts("2026-12-13T05:00"), "landed", ts("2026-12-13T06:30"),
		run{stage: "integrate", state: "succeeded", routing: "landed", created: ts("2026-12-13T06:00"), ended: ts("2026-12-13T06:30")})
	r.task(t, 3, "cancelled", "implement", ts("2026-12-12T12:00"), "cancelled", ts("2026-12-12T20:00"),
		run{stage: "implement", state: "stopped", created: ts("2026-12-12T13:00"), ended: ts("2026-12-12T20:00")})
	r.task(t, 4, "done", "review", ts("2026-12-11T08:00"), "review_exhausted", ts("2026-12-12T15:00"),
		run{stage: "review", state: "succeeded", routing: "changes", created: ts("2026-12-12T14:00"), ended: ts("2026-12-12T15:00"), cost: "20.00"})
	r.task(t, 5, "done", "review", ts("2026-12-11T09:00"), "review_exhausted", ts("2026-12-12T18:00"),
		run{stage: "review", state: "succeeded", routing: "changes", created: ts("2026-12-12T17:00"), ended: ts("2026-12-12T18:00")})
	r.task(t, 6, "done", "implement", ts("2026-12-12T20:00"), "failed", ts("2026-12-12T23:00"),
		run{stage: "implement", state: "failed", failure: "budget_exhausted", created: ts("2026-12-12T21:00"), ended: ts("2026-12-12T23:00"), cost: "9.30"})
	r.task(t, 8, "done", "check", ts("2026-12-12T22:00"), "check_exhausted", ts("2026-12-13T01:00"),
		run{stage: "check", state: "succeeded", routing: "failed", created: ts("2026-12-13T00:00"), ended: ts("2026-12-13T01:00")})
	// Ended before the window: neither counted nor costed.
	r.task(t, 7, "done", "integrate", ts("2026-12-12T04:00"), "landed", ts("2026-12-12T06:00"),
		run{stage: "integrate", state: "succeeded", routing: "landed", created: ts("2026-12-12T05:00"), ended: ts("2026-12-12T06:00"), cost: "100.00"})

	// Stuck past 96 hours, that is since before 07:00 UTC on 2026-12-09, or not.
	s11 := r.task(t, 11, "running", "implement", ts("2026-12-07T23:00"), "", "",
		run{stage: "implement", state: "running", created: ts("2026-12-08T00:00")})
	s12 := r.task(t, 12, "running", "implement", ts("2026-12-06T23:00"), "", "",
		run{stage: "implement", state: "failed", created: ts("2026-12-07T00:00"), ended: ts("2026-12-07T01:00")},
		run{stage: "implement", state: "waiting", attempt: 2, created: ts("2026-12-12T00:00")})
	r.task(t, 13, "running", "implement", ts("2026-12-10T23:00"), "", "",
		run{stage: "implement", state: "running", created: ts("2026-12-11T00:00")})
	s14 := r.task(t, 14, "running", "implement", ts("2026-11-30T23:00"), "", "",
		run{stage: "implement", state: "running", created: ts("2026-12-01T00:00")})
	r.task(t, 15, "running", "implement", ts("2026-12-01T23:00"), "", "",
		run{stage: "implement", state: "running", created: ts("2026-12-02T00:00")})
	s16 := r.task(t, 16, "blocked", "implement", ts("2026-12-03T23:00"), "", "",
		run{stage: "implement", state: "failed", created: ts("2026-12-04T00:00"), ended: ts("2026-12-05T00:00")})
	r.gate(t, 16, ts("2026-12-05T00:00"))
	r.task(t, 17, "blocked", "implement", ts("2026-11-30T23:00"), "", "",
		run{stage: "implement", state: "failed", created: ts("2026-12-01T00:00"), ended: ts("2026-12-12T00:00")})
	r.gate(t, 17, ts("2026-12-12T00:00"))
	s18 := r.task(t, 18, "queued", "", ts("2026-12-04T00:00"), "", "")
	r.task(t, 19, "backlog", "", ts("2026-11-26T00:00"), "", "")
	s20 := r.task(t, 20, "running", "review", ts("2026-11-26T23:00"), "", "",
		run{stage: "implement", state: "succeeded", routing: "done", created: ts("2026-11-27T00:00"), ended: ts("2026-11-28T00:00")},
		run{stage: "check", state: "succeeded", routing: "passed", created: ts("2026-11-28T01:00"), ended: ts("2026-11-28T02:00")},
		run{stage: "review", state: "running", created: ts("2026-12-03T00:00")})
	r.task(t, 21, "running", "implement", ts("2026-11-30T23:00"), "", "",
		run{stage: "implement", state: "succeeded", routing: "done", created: ts("2026-12-01T00:00"), ended: ts("2026-12-02T00:00")},
		run{stage: "check", state: "succeeded", routing: "failed", created: ts("2026-12-05T00:00"), ended: ts("2026-12-05T01:00")},
		run{stage: "implement", state: "running", attempt: 2, created: ts("2026-12-10T00:00")})
	r.task(t, 22, "queued", "", ts("2026-12-12T00:00"), "", "")

	r.pass(t, slot)
	want(t, strings.Join(r.hook.contents(), "\n---\n"), "faro за 24ч: влито 2 · отменено 1 · не дожало 4 (review 2, check 1, implement 1) · $42\n"+
		fmt.Sprintf("Застряли (>96ч): implement — 4 (#%d, #%d, #%d) · gate — 1 (#%d) · queued — 1 (#%d) · review — 1 (#%d)",
			s11, s12, s14, s16, s18, s20))
}

// With nothing ended, no cost and nothing stuck in the window the digest is
// the one line "faro: тихо".
func TestQuietDigestIsOneLine(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	r.task(t, 1, "done", "integrate", ts("2026-12-10T08:00"), "landed", ts("2026-12-10T10:00"),
		run{stage: "integrate", state: "succeeded", routing: "landed", created: ts("2026-12-10T09:00"), ended: ts("2026-12-10T10:00"), cost: "3.00"})
	r.task(t, 2, "running", "implement", ts("2026-12-13T04:00"), "", "",
		run{stage: "implement", state: "running", created: ts("2026-12-13T05:00")})
	r.pass(t, slot)
	want(t, strings.Join(r.hook.contents(), "\n---\n"), "faro: тихо")
}

// With quota data for an account the digest carries an accounts line naming it.
func TestDigestNamesTheAccountsWithQuotaData(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	r.task(t, 1, "done", "integrate", ts("2026-12-12T08:00"), "landed", ts("2026-12-12T10:00"),
		run{stage: "integrate", state: "succeeded", routing: "landed", created: ts("2026-12-12T09:00"), ended: ts("2026-12-12T10:00")})
	runID := scalar[string](t, r.f.db, "SELECT id FROM stage_runs WHERE task_id=?", id(1))
	write(t, r.f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
 VALUES('primary-account','default','seven_day','allowed',41.0,?,?,'turn',?)`, ts("2026-12-16T00:00"), ts("2026-12-12T10:00"), runID)
	r.pass(t, slot)
	posts := r.hook.contents()
	want(t, len(posts), 1)
	lines := strings.Split(posts[0], "\n")
	if !strings.HasPrefix(lines[0], "faro за 24ч: влито 1 ") {
		t.Errorf("digest opens with %q", lines[0])
	}
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "Аккаунты: ") || !strings.Contains(last, "primary-account") {
		t.Errorf("digest lacks the accounts line naming primary-account:\n%s", posts[0])
	}
}

// digestDays lists the days of the recorded digests, in order.
func digestDays(t *testing.T, r *discordRig) string {
	t.Helper()
	return scalar[string](t, r.f.peer, `SELECT coalesce(group_concat(day, ','), '') FROM (SELECT json_extract(payload_json,'$.day') AS day
		FROM events WHERE kind='digest.composed' ORDER BY seq)`)
}

// Nothing goes out before the slot; at it one digest does, and no later pass
// that day, before or after a restart, sends another; the next day's goes out
// at its own slot. Each is recorded once with its local day.
func TestDigestGoesOutOncePerDayAcrossRestarts(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	r.pass(t, "2026-12-13T06:59:59.000000000Z")
	want(t, len(r.hook.contents()), 0)
	r.pass(t, slot)
	want(t, len(r.hook.contents()), 1)
	r.pass(t, "2026-12-13T07:30:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.start(t)
	r.pass(t, "2026-12-13T08:00:00.000000000Z")
	r.pass(t, "2026-12-13T21:59:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.pass(t, "2026-12-14T06:59:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.start(t)
	r.pass(t, "2026-12-14T07:00:00.000000000Z")
	want(t, len(r.hook.contents()), 2)
	want(t, digestDays(t, r), "2026-12-13,2026-12-14")
}

// A slot passed while Faro was down goes out once at the next start the same
// day; a day that has gone by is not sent late.
func TestMissedDigestGoesOutAtTheNextStartTheSameDay(t *testing.T) {
	r := newDiscordRig(t, false, nil)
	r.now = instant("2026-12-13T12:00:00.000000000Z")
	r.start(t)
	r.pass(t, "2026-12-13T12:00:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.pass(t, "2026-12-13T13:00:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.now = instant("2026-12-15T05:00:00.000000000Z")
	r.start(t)
	r.pass(t, "2026-12-15T05:00:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	want(t, digestDays(t, r), "2026-12-13")
}

// The slot and the day follow the configured time zone and time.
func TestDigestFollowsTheConfiguredSlot(t *testing.T) {
	r := newDiscordRig(t, false, func(cfg *contract.Config) {
		cfg.Notify.Discord.DigestAt, cfg.Notify.Discord.Timezone = "23:30", "UTC"
	})
	r.pass(t, "2026-12-13T23:29:00.000000000Z")
	want(t, len(r.hook.contents()), 0)
	r.pass(t, "2026-12-13T23:30:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	r.pass(t, "2026-12-14T00:10:00.000000000Z")
	want(t, len(r.hook.contents()), 1)
	want(t, digestDays(t, r), "2026-12-13")
}
