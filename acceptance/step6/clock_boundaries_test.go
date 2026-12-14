package step6_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"modernc.org/sqlite"
)

// SQLite calls the authorizer before executing BEGIN and acquiring the reservation.
func beforeBegin(t *testing.T, db *sql.DB, visit func()) {
	t.Helper()
	onConnection(t, db, func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, op, _, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthTransaction && op == "BEGIN" {
				visit()
			}
			return sqlite.AuthorizerOK
		})
	})
}

func TestIntakeBeforeSchedulerReservation(t *testing.T) {
	for _, order := range []struct {
		name  string
		begin int
	}{
		{"first-reservation", 1},
		{"after-first-decision", 2},
	} {
		t.Run(order.name, func(t *testing.T) {
			f := setup(t)
			f.deadlineGate(t, 10)
			const submittedAt = "2026-11-26T00:31:00.000000000Z"
			now := instant(gateTime)
			e := engine.New(f.db, f.cfg, suiteRoles(), func() time.Time { return now }, nil)
			peer := *f
			peer.db = f.peer
			h := peer.handler(peer.engine(submittedAt, nil))
			var begins int
			var task contract.UUID
			beforeBegin(t, f.db, func() {
				begins++
				if begins == order.begin {
					now = instant(submittedAt)
					reply := request(t, h, "/v1/tasks", token, intake(t, "intake-at-begin"), 201, "")
					task = contract.UUID(reply["task_id"].(string))
				}
			})
			must(t, e.Schedule(t.Context()))
			if task == "" {
				t.Fatal("intake did not commit at the scheduling boundary")
			}
			run, _, _ := claimedJob(t, f, task)
			want(t, scalar[bool](t, f.peer, `SELECT sub.seq < answer.seq
				FROM events sub JOIN events answer ON answer.task_id=?
				WHERE sub.task_id=? AND sub.kind='task.submitted' AND answer.kind='gate.answered'`,
				id(10), task), order.begin == 1)
			want(t, scalar[string](t, f.peer, "SELECT ts FROM events WHERE task_id=? AND kind='task.claimed'", task), submittedAt)
			want(t, scalar[string](t, f.peer, "SELECT created_at FROM stage_runs WHERE id=?", run), submittedAt)
			want(t, scalar[string](t, f.peer, "SELECT created_at||'/'||updated_at FROM tasks WHERE id=?", task), submittedAt+"/"+submittedAt)
		})
	}
}

func TestRunSurvivesCompetingIntake(t *testing.T) {
	f := setup(t)
	f.db.SetMaxOpenConns(2)
	f.deadlineGate(t, 30)
	body := encoded(t, intake(t, "writer-at-deadline"))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		clock := func() time.Time { return instant(gateTime).Add(time.Since(start) - time.Nanosecond) }
		held, release := make(chan struct{}), make(chan struct{})
		var holdIntake atomic.Bool
		e := engine.New(f.db, f.cfg, suiteRoles(), clock, func() {
			if holdIntake.CompareAndSwap(true, false) {
				close(held)
				<-release
			}
		})
		done := make(chan error, 1)
		go func() { done <- e.Run(ctx) }()
		synctest.Wait()
		want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", id(330)), "open")

		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/tasks", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		reply := httptest.NewRecorder()
		holdIntake.Store(true)
		intakeDone := make(chan struct{})
		go func() {
			defer close(intakeDone)
			f.handler(e).ServeHTTP(reply, req)
		}()
		defer func() { <-intakeDone }()
		func() {
			defer close(release)
			synctest.Wait()
			select {
			case <-held:
			default:
				t.Fatal("intake did not reach its reserved transaction")
			}
			// The deadline wakes Run while the HTTP writer still holds its reservation.
			advance(time.Nanosecond)
			synctest.Wait()
			select {
			case err := <-done:
				t.Fatalf("Run exited while intake held the write reservation: %v", err)
			default:
			}
		}()
		<-intakeDone
		if reply.Code != http.StatusCreated {
			t.Fatalf("intake returned %d: %s", reply.Code, reply.Body)
		}
		// Let SQLite's busy retry wake if Run could open a second connection.
		advance(20 * time.Millisecond)
		synctest.Wait()
		checkGateDefault(t, f)
		want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN tasks t ON t.id=o.task_id
			WHERE t.idempotency_key='writer-at-deadline' AND o.kind='start_job' AND o.state='pending'`), 1)
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestDispatchClaimUsesReservedTime(t *testing.T) {
	for _, tc := range []struct {
		name, reservedAt, state string
		claimed                 int64
	}{
		{"clock-rollback", epoch, "pending", 0},
		{"eligible-again", gateTime, "dispatched", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			// Only a notification is deferred (not_before); this retry is due at minute.
			payload := object{"notification_id": id(81), "target": *f.cfg.Notify.Target,
				"template": "gate_opened", "about_event_id": id(1)}
			write(t, f.db, `INSERT INTO outbox(id,kind,caused_by_event,payload_json,state,created_at,not_before)
 VALUES(?,'send_notification',?,?,'pending',?,?)`, id(80), id(1), encoded(t, payload), epoch, minute)
			now := instant(minute)
			e := engine.New(f.db, f.cfg, suiteRoles(), func() time.Time { return now }, nil)
			beforeBegin(t, f.db, func() { now = instant(tc.reservedAt) })
			var selected bool
			sends := int64(0)
			f.dispatch(t, func(ctx context.Context, command string, seen int64, selectionTime string) (int64, error) {
				selected = true
				want(t, command, id(80))
				want(t, seen, int64(0))
				n, err := e.ClaimCommandAttempt(ctx, command, seen, selectionTime)
				must(t, err)
				want(t, n, tc.claimed)
				return n, nil
			}, func(c contract.CommandRecord, attempt int64) error {
				sends++
				want(t, string(c.ID), id(80))
				want(t, attempt, int64(1))
				return nil
			})
			want(t, selected, true)
			want(t, sends, tc.claimed)
			want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", id(80)), tc.state)
			want(t, scalar[int64](t, f.peer, "SELECT attempts FROM outbox WHERE id=?", id(80)), tc.claimed)
			var dispatched sql.NullString
			if tc.claimed == 1 {
				dispatched = sql.NullString{String: tc.reservedAt, Valid: true}
			}
			want(t, scalar[sql.NullString](t, f.peer, "SELECT dispatched_at FROM outbox WHERE id=?", id(80)), dispatched)
		})
	}
}
