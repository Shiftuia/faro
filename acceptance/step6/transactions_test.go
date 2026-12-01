package step6_test

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/Shiftuia/faro/store"
	"modernc.org/sqlite"
)

// Each row supplies a competing committed write, the production operation and
// durable postconditions. The synchronous callback is the barrier. The SQLite
// reservation itself decides whether the competing writer can enter.
type raceCase struct {
	compete     func(*sql.Conn)
	afterCommit func()
	apply       func(afterRead func(), competitorFirst bool)
	verify      func(competitorFirst bool)
}

func attempt(t *testing.T, f *fixture, c raceCase) bool {
	t.Helper()
	conn, err := f.peer.Conn(t.Context())
	must(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&255 == 5 {
		return false // SQLITE_BUSY
	}
	must(t, err)
	defer func() { _, _ = conn.ExecContext(t.Context(), "ROLLBACK") }()
	if c.compete != nil {
		c.compete(conn)
	}
	write(t, conn, "COMMIT")
	return true
}

func onConnection(t *testing.T, db *sql.DB, install func(any) error) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	must(t, err)
	defer func() { _ = conn.Close() }()
	must(t, conn.Raw(install))
}

// Count transactions that commit row changes during one public writer call.
// This also detects a split after the first successful write, regardless of
// whether the implementation writes events, state or outbox rows first.
func countWriteCommits(t *testing.T, db *sql.DB) *atomic.Int32 {
	t.Helper()
	var dirty atomic.Bool
	var count atomic.Int32
	onConnection(t, db, func(raw any) error {
		hooks := raw.(sqlite.HookRegisterer)
		hooks.RegisterPreUpdateHook(func(row sqlite.SQLitePreUpdateData) {
			if row.DatabaseName == "main" {
				dirty.Store(true)
			}
		})
		hooks.RegisterCommitHook(func() int32 {
			if dirty.Swap(false) {
				count.Add(1)
			}
			return 0
		})
		hooks.RegisterRollbackHook(func() { dirty.Store(false) })
		return nil
	})
	return &count
}

// SQLite reports actual row changes and transaction completion independently of
// the observer in the production writer. A release followed by immediate
// reacquisition must also fail the probe.
type transactionWatch struct{ armed, applied, endedEarly atomic.Bool }

func (w *transactionWatch) install(raw any) error {
	hooks := raw.(sqlite.HookRegisterer)
	end := func() {
		if w.armed.Load() && !w.applied.Load() {
			w.endedEarly.Store(true)
		}
	}
	hooks.RegisterCommitHook(func() int32 { end(); return 0 })
	hooks.RegisterRollbackHook(end)
	hooks.RegisterPreUpdateHook(func(row sqlite.SQLitePreUpdateData) {
		if w.armed.Load() && row.DatabaseName == "main" {
			w.applied.Store(true)
		}
	})
	return nil
}

func probe(t *testing.T, f *fixture, c raceCase, before bool) {
	t.Helper()
	committed := false
	compete := func() {
		t.Helper()
		committed = attempt(t, f, c)
		if committed && c.afterCommit != nil {
			c.afterCommit()
		}
	}
	if before {
		compete()
		want(t, committed, true)
	}
	hit := false
	unprotected := false
	var watch transactionWatch
	if !before {
		onConnection(t, f.db, watch.install)
		checkReads(t, f, func(table, column string) bool {
			return !hit && (table == "tasks" || table == "stage_runs" || table == "switches" ||
				table == "outbox" || table == "gates" || (table == "events" && column == "idempotency_key"))
		}, func() { watch.armed.Store(true) })
	}
	c.apply(func() {
		if hit {
			return
		}
		hit = true
		if !before {
			compete()
			unprotected = committed
			want(t, watch.armed.Load(), true)
		}
	}, before)
	watch.armed.Store(false)
	if !before {
		want(t, hit, true)
		if !committed {
			compete()
			want(t, committed, true)
		}
	}
	c.verify(before || unprotected)
	if !before && (!watch.applied.Load() || watch.endedEarly.Load()) {
		t.Error("proposal transaction ended before its application wrote to the database")
	}
	if unprotected {
		t.Error("independent writer committed between production read and apply")
	}
}

// INV-9
func TestWriterTransactions(t *testing.T) {
	cases := []struct {
		name  string
		build func(*testing.T, *fixture) raceCase
	}{
		{"FR34-pinned", func(t *testing.T, f *fixture) raceCase { return admission(t, f, "retry") }},
		{"FR26-unpinned", func(t *testing.T, f *fixture) raceCase { return admission(t, f, "execute") }},
		{"FR25-vault", func(t *testing.T, f *fixture) raceCase { return admission(t, f, "vault") }},
		{"FR23-claim", func(t *testing.T, f *fixture) raceCase { return slots(t, f, true) }},
		{"FR23-admit", func(t *testing.T, f *fixture) raceCase { return slots(t, f, false) }},
		{"cancel-admission", cancelAdmission}, {"same-intake-key", sameKeyIntake},
		{"FR76-intake", pausedIntake}, {"H6-maintenance", maintenance}, {"R11-expiry", expiry},
	}
	for _, tc := range cases {
		for _, order := range []string{"competing-commit-first", "between-read-and-apply"} {
			t.Run(tc.name+"/"+order, func(t *testing.T) {
				f := setup(t)
				probe(t, f, tc.build(t, f), order == "competing-commit-first")
			})
		}
	}
}

func admission(t *testing.T, f *fixture, mode string) raceCase {
	f.waiting(t, f.db, 10, mode, "p2")
	// The second writer makes a higher-priority run eligible, then drains using
	// the real scheduler on its own pool. Only the first writer can take the slot.
	peer := *f
	peer.db = f.peer
	peer.peer = f.db
	competitorMode := "execute"
	if mode == "vault" {
		competitorMode = "vault"
	}
	if mode == "retry" {
		// A free alternative must never take a retry off its original route.
		spare := f.cfg.Routing.Accounts[0]
		spare.ID = "spare"
		spare.TokenFile = "/accounts/spare.token"
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, spare)
		peer.cfg = f.cfg
	}
	return raceCase{
		compete:     func(conn *sql.Conn) { f.waiting(t, conn, 20, competitorMode, "p1") },
		afterCommit: func() { must(t, peer.engine(minute, nil).Schedule(t.Context())) },
		apply:       func(afterRead func(), _ bool) { must(t, f.engine(minute, afterRead).Schedule(t.Context())) },
		verify: func(first bool) {
			winner, loser := 10, 20
			if first {
				winner, loser = 20, 10
			}
			var condition string
			if mode == "vault" {
				condition = "repo_lease_repo_id='second-brain'"
			} else {
				condition = "account_id='primary-account'"
			}
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE state='starting' AND "+condition), 1)
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=? AND "+condition, id(winner+200)), "starting")
			if mode == "retry" && !first {
				want(t, scalar[string](t, f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", id(210)), "pinned-model")
				// The unpinned competitor can take the spare on the later writer turn.
				want(t, scalar[string](t, f.peer, "SELECT account_id FROM stage_runs WHERE id=? AND state='starting'", id(220)), "spare")
			} else {
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", id(loser+200)), "waiting")
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)
			}
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.caused_by_event JOIN stage_runs r ON r.id=o.stage_run_id
   WHERE o.kind='start_job' AND e.kind='stage_run.admitted' AND e.stage_run_id=r.id AND r.id=? AND o.state='pending'
   AND ((r.kind='deliver' AND r.repo_lease_fencing_token=e.seq AND json_extract(o.payload_json,'$.job.fencing_token')=e.seq)
   OR (r.kind='execute' AND json_extract(o.payload_json,'$.job.spec.agent.route.account_id')=r.account_id
   AND json_extract(o.payload_json,'$.job.spec.agent.route.model')=r.resolved_model))`, id(winner+200)), 1)
		}}
}

func operatorSwitch(t *testing.T, db sqlWriter, n int, kind string, value int, ts string, expires any) {
	t.Helper()
	p := object{"kind": kind, "value": value, "cause": "operator", "reason": "capacity change", "expires_at": expires, "expires_set_seq": nil, "switch_id": id(n)}
	write(t, db, `INSERT INTO events(id,kind,ts,actor_kind,actor_id,idempotency_key,payload_json) VALUES(?,'switch.set',?,'human','reviewer',?,?)`, id(n+1000), ts, id(n), encoded(t, p))
	write(t, db, "UPDATE switches SET superseded_at=? WHERE kind=? AND superseded_at IS NULL", ts, kind)
	write(t, db, `INSERT INTO switches(id,kind,value_int,cause,actor_kind,actor_id,reason,created_at,expires_at,set_event_id)
 VALUES(?,?,?,'operator','human','reviewer','capacity change',?,?,?)`, id(n), kind, value, ts, expires, id(n+1000))
}

func slots(t *testing.T, f *fixture, claim bool) raceCase {
	// Keep an active holder throughout the cut. Give the subject enough
	// account capacity so only the slot override blocks it.
	f.cfg.Routing.Accounts[0].MaxConcurrent = 2
	f.waiting(t, f.db, 20, "execute", "p1")
	must(t, f.engine(epoch, nil).Schedule(t.Context()))
	if claim {
		f.task(t, f.db, 10, "queued", "execute", "p2", nil, f.decl.Ref)
	} else {
		f.waiting(t, f.db, 10, "execute", "p2")
	}
	limit := 0
	if claim {
		limit = 1
	} // Equal to the holder count. Zero is below current usage.
	return raceCase{
		compete: func(conn *sql.Conn) { operatorSwitch(t, conn, 50, "agent_slots", limit, minute, nil) },
		apply:   func(h func(), _ bool) { must(t, f.engine(minute, h).Schedule(t.Context())) },
		verify: func(first bool) {
			must(t, f.engine(minute, nil).Schedule(t.Context()))
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", id(220)), "starting")
			n := 1
			if first {
				n = 0
			}
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE task_id=? AND kind='start_job'", id(10)), n)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind='stage_run.admitted' AND seq < (SELECT seq FROM events WHERE id=?)", id(10), id(1050)), n)
			if claim {
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind='task.claimed'", id(10)), n)
				if first {
					want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", id(10)), "queued")
				}
			} else if first {
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", id(210)), "waiting")
			}
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)
		}}
}

func pausedIntake(t *testing.T, f *fixture) raceCase {
	s := intake(t, "accepted-before-pause")
	s["reject_if_paused"] = true
	old := request(t, f.handler(f.engine(epoch, nil)), "/v1/tasks", token, s, 201, "")
	fresh := intake(t, "pause-race")
	fresh["reject_if_paused"] = true
	return raceCase{
		compete: func(conn *sql.Conn) { operatorSwitch(t, conn, 50, "pause", 1, minute, nil) },
		apply: func(h func(), first bool) {
			status, code := 201, ""
			if first {
				status, code = 409, "paused"
			}
			request(t, f.handler(f.engine(minute, h)), "/v1/tasks", token, fresh, status, code)
		},
		verify: func(first bool) {
			h := f.handler(f.engine(minute, nil))
			expected := 1
			if first {
				expected = 0
			}
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE idempotency_key='pause-race'"), expected)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM tasks WHERE idempotency_key='pause-race'"), expected)
			n := total(t, f, "events")
			keyRead := observeEventKey(t, f)
			r := request(t, h, "/v1/tasks", token, s, 200, "")
			want(t, keyRead.Load(), true)
			want(t, r["task_id"], old["task_id"])
			want(t, r["seq"], old["seq"])
			want(t, r["created"], any(false))
			s["title"] = "other hash"
			request(t, h, "/v1/tasks", token, s, 409, "idempotency_conflict")
			// This actor/key exists only in events. A task-only lookup would report paused.
			cross := intake(t, id(50))
			cross["reject_if_paused"] = true
			request(t, h, "/v1/tasks", token, cross, 409, "idempotency_conflict")
			want(t, total(t, f, "events"), n)
			want(t, total(t, f, "outbox"), 0)
			request(t, h, "/v1/tasks", token, intake(t, "queue-while-paused"), 201, "")
			if first {
				request(t, h, "/v1/switches", token, switchBody("resume", "pause", 0), 200, "")
				request(t, h, "/v1/tasks", token, fresh, 201, "")
			}
		}}
}

// The authorizer runs when SQLite prepares the decision read, independently
// of afterRead. A zero-timeout peer reservation must already be busy.
func checkReads(t *testing.T, f *fixture, match func(table, column string) bool, observed func()) {
	t.Helper()
	onConnection(t, f.db, func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, db, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthRead && (db == "main" || db == "") && match(table, column) {
				observed()
				if attempt(t, f, raceCase{}) {
					t.Errorf("writer reservation missing at SQLite read of %s.%s", table, column)
				}
			}
			return sqlite.AuthorizerOK
		})
	})
}

func observeEventKey(t *testing.T, f *fixture) *atomic.Bool {
	t.Helper()
	seen := new(atomic.Bool)
	checkReads(t, f, func(table, column string) bool {
		return table == "events" && column == "idempotency_key"
	}, func() { seen.Store(true) })
	return seen
}

func maintenance(t *testing.T, f *fixture) raceCase {
	f.maint(t, 80, "dispatched", 1)
	r := gcReport(t, 80)
	return raceCase{
		compete: func(conn *sql.Conn) {
			q := store.New(conn)
			must(t, q.RequeueDispatchedCommands(t.Context()))
			_, err := q.ClaimCommandAttempt(t.Context(), id(80), 1, minute)
			must(t, err)
		},
		apply: func(h func(), _ bool) { must(t, f.engine(minute, h).Submit(t.Context(), r)) },
		verify: func(first bool) {
			if first {
				want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=?", id(80)), "dispatched/2")
				want(t, total(t, f, "outbox"), 1)
				want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='event.rejected' AND json_extract(payload_json,'$.reason_code')='stale_attempt'
   AND json_extract(payload_json,'$.rejected_kind')='command.finished'`), 1)
				two := 2
				r.CausationAttempt = &two
				must(t, f.engine(minute, nil).Submit(t.Context(), r))
			}
			current := 1
			if first {
				current = 2
			}
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox old JOIN events e ON e.id=old.result_event_id JOIN outbox next ON next.caused_by_event=e.id
  WHERE old.id=? AND old.state='done' AND old.attempts=? AND e.kind='command.finished' AND e.causation_id=old.id AND e.causation_attempt=old.attempts
  AND next.kind='run_maintenance' AND next.state='pending' AND json_extract(next.payload_json,'$.kind')='gc'
  AND json_extract(next.payload_json,'$.trigger')='schedule' AND next.not_before=?`, id(80), current, "2026-11-26T01:01:00.000000000Z"), 1)
			want(t, total(t, f, "outbox"), 2)
		}}
}

func expiry(t *testing.T, f *fixture) raceCase {
	operatorSwitch(t, f.db, 50, "pause", 1, epoch, minute)
	return raceCase{
		compete: func(conn *sql.Conn) { operatorSwitch(t, conn, 51, "pause", 1, minute, nil) },
		apply:   func(h func(), _ bool) { must(t, f.engine(minute, h).Schedule(t.Context())) },
		verify: func(first bool) {
			expected := 1
			if first {
				expected = 0
			}
			want(t, scalar[string](t, f.peer, "SELECT id FROM switches WHERE kind='pause' AND superseded_at IS NULL AND value_int=1"), id(51))
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='switch.set' AND json_extract(payload_json,'$.cause')='expired'
  AND json_extract(payload_json,'$.expires_set_seq')=(SELECT seq FROM events WHERE id=?) AND seq<(SELECT seq FROM events WHERE id=?)`, id(1050), id(1051)), expected)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='send_notification'"), expected)
		}}
}

func cancelAdmission(t *testing.T, f *fixture) raceCase {
	f.waiting(t, f.db, 10, "execute", "p2")
	peer := *f
	peer.db = f.peer
	return raceCase{
		afterCommit: func() {
			request(t, peer.handler(peer.engine(minute, nil)), "/v1/tasks/"+id(10)+"/cancel", token, cancelBody("cancel-race"), 200, "")
		},
		apply: func(h func(), _ bool) { must(t, f.engine(minute, h).Schedule(t.Context())) },
		verify: func(first bool) {
			if first {
				want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", id(10)), "cancelled")
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=? AND stop_cause='cancel'", id(210)), "stopped")
				want(t, total(t, f, "outbox"), 0)
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.admitted'"), 0)
				return
			}
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=? AND stop_cause='cancel'", id(210)), "stopping")
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events a JOIN events c ON c.task_id=a.task_id
				JOIN outbox start ON start.caused_by_event=a.id JOIN outbox stop ON stop.caused_by_event=c.id
				WHERE a.task_id=? AND a.kind='stage_run.admitted' AND c.kind='task.cancelled' AND a.seq<c.seq
				AND start.kind='start_job' AND stop.kind='stop_job' AND start.stage_run_id=stop.stage_run_id`, id(10)), 1)
		},
	}
}

func sameKeyIntake(t *testing.T, f *fixture) raceCase {
	a := intake(t, "same-key")
	b := intake(t, "same-key")
	b["title"] = "Second writer's request"
	peer := *f
	peer.db = f.peer
	// The competitor enters the HTTP handler after winning the peer reservation.
	// In the other order it can only enter after the first HTTP write commits.
	peerStatus, peerCode := 201, ""
	return raceCase{
		afterCommit: func() {
			request(t, peer.handler(peer.engine(minute, nil)), "/v1/tasks", token, b, peerStatus, peerCode)
		},
		apply: func(h func(), first bool) {
			status, code := 201, ""
			if first {
				status, code = 409, "idempotency_conflict"
			}
			peerStatus, peerCode = 409, "idempotency_conflict"
			request(t, f.handler(f.engine(minute, h)), "/v1/tasks", token, a, status, code)
		},
		verify: func(first bool) {
			winner := a
			if first {
				winner = b
			}
			want(t, total(t, f, "tasks"), 1)
			want(t, scalar[string](t, f.peer, "SELECT title FROM tasks"), winner["title"].(string))
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE idempotency_key='same-key'"), 1)
			reply := request(t, f.handler(f.engine(minute, nil)), "/v1/tasks", token, winner, 200, "")
			want(t, reply["created"], any(false))
		},
	}
}
