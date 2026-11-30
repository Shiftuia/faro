package step7_test

import (
	leases "github.com/Shiftuia/faro/adapters/hostres"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"modernc.org/sqlite"
)

// INV-21
func TestAbandonedHistoryInputsAtWriterReservation(t *testing.T) {
	for _, input := range []string{"reset signal", "lease reply", "SSE warning"} {
		t.Run(input, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("reset-at-writer")
				next := b.prepare("intent-in-next-history")
				b.seedView(cmd, 50, "granted", 0, 7)
				b.start()
				stream, poll := b.next(events), b.poll(50)
				equal(t, b.cursor(), "0/0")
				equal(t, b.projection(cmd), "held/7")
				equal(t, b.lostRuns(), 0)

				// The request is in flight in history 0. The competing reset
				// commits just as the reply tries to enter the writer.
				reset := b.resetAtNextReservation(next)
				switch input {
				case "reset signal":
					cursorUnknown(t, stream)
				case "lease reply":
					poll.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "expired", 77))
				case "SSE warning":
					// Sequence and instance still match after the reset. The
					// generation is the only fence against importing this frame.
					stream.stream(t, warning(1))
				}
				b.pump()
				if !reset.Load() {
					t.Fatal("reply did not reach the SQLite writer reservation")
				}
				equal(t, b.cursor(), "1/0")
				equal(t, b.projection(cmd), "lost/7")
				equal(t, b.lostRuns(), 1)
				equal(t, b.state(next), "starting/-")
				equal(t, value[string](t, b.peer, `SELECT json_extract(broker_ref,'$.session_id') || '/' || json_extract(broker_ref,'$.request_id') FROM stage_runs WHERE id=?`, *next.StageRunID), fresh+"/"+string(next.ID))
				equal(t, b.resetAlerts(), 1)
				equal(t, b.imports(), 0)
				equal(t, b.notifications(), 0)
				equal(t, value[int](t, b.peer, `SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?`, *cmd.StageRunID), 1)
				equal(t, value[int](t, b.peer, `SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.capacity_observed'`, *cmd.StageRunID), 1)
			})
		})
	}
}

func (b *lab) resetAtNextReservation(next contract.CommandRecord) *atomic.Bool {
	t := b.t
	t.Helper()
	competing := leases.StateFor(engine.New(b.peer, b.cfg, contract.GitSHA(strings.Repeat("a", 40)), time.Now, nil))
	var started, committed atomic.Bool
	conn, err := b.db.Conn(t.Context())
	must(t, err)
	must(t, conn.Raw(func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, op, _, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthTransaction && op == "BEGIN" && started.CompareAndSwap(false, true) {
				// SQLite authorizes BEGIN before taking its writer lock.
				if err := competing.ResetHostresHistory(t.Context(), host, 0); err != nil {
					t.Errorf("competing history reset: %v", err)
					return sqlite.AuthorizerOK
				}
				set, err := competing.SetHostresIntent(t.Context(), leases.IntentChange{
					HostID: host, StageRunID: *next.StageRunID, RequestID: string(next.ID),
					To: contract.UUID(fresh), HistoryGen: 1,
				})
				if err != nil || !set {
					t.Errorf("record intent in history 1: set=%v, err=%v", set, err)
				}
				committed.Store(true)
			}
			return sqlite.AuthorizerOK
		})
	}))
	must(t, conn.Close())
	return &committed
}

func cursorUnknown(t *testing.T, c *call) {
	t.Helper()
	c.json(t, http.StatusGone, "error", object{"code": "cursor_unknown", "message": "saved cursor is absent"})
}
