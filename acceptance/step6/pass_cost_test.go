package step6_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/store"
	"modernc.org/sqlite"
)

// Task 16927: the daemon repeats its dispatch, maintenance and notification
// passes every second for as long as it lives, while the outbox keeps every
// command it ever ran. A pass's cost is counted as the database pages it reads
// (page-cache hits plus misses on the pool's only connection), which is
// deterministic for one database and one plan, unlike wall or CPU time.

const (
	// historyRuns is how many ended stage runs the seeded history holds: each
	// leaves one done start_job and two sent notifications, as a daemon that
	// ran for some days keeps them.
	historyRuns = 400
	// historyJobBytes is about the size of a stored start_job payload.
	historyJobBytes = 6000
	// historyEnded is when the seeded history ended: days before the fixture's
	// clock, so no seeded send falls inside any rate-limit interval.
	historyEnded = "2026-11-20T00:00:00.000000000Z"
	// pageSlack is how many more pages a pass may read over the long history
	// than over an empty one: the deeper b-trees of the same lookups. Reading
	// the history itself costs one page per stored start_job or more.
	pageSlack = 32
)

// seedHistory stores historyRuns ended start_job commands and, for each, a sent
// alert and a sent gate_opened notification to the configured target with
// their command.finished events, all ended at historyEnded.
func (f *fixture) seedHistory(t *testing.T) {
	t.Helper()
	tx, err := f.db.BeginTx(t.Context(), nil)
	must(t, err)
	job := encoded(t, object{"job": object{"brief": strings.Repeat("b", historyJobBytes)}})
	for i := range historyRuns {
		start := id(0x300000 + i)
		write(t, tx, `INSERT INTO outbox(id,kind,caused_by_event,payload_json,state,attempts,created_at,dispatched_at,done_at)
 VALUES(?,'start_job',?,?,'done',1,?,?,?)`, start, id(1), job, historyEnded, historyEnded, historyEnded)
		for k, template := range []string{"alert", "gate_opened"} {
			n := 2*i + k
			command, finished := id(0x100000+n), id(0x200000+n)
			write(t, tx, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,causation_kind,causation_id,causation_attempt,payload_json)
 VALUES(?,?,'command.finished','system','engine','command',?,1,?)`, finished, historyEnded, command,
				encoded(t, object{"command_id": command, "kind": "send_notification", "ok": true,
					"result": object{"message_ref": "message-" + command}}))
			payload := object{"notification_id": id(0x400000 + n), "target": *f.cfg.Notify.Target,
				"template": template, "about_event_id": id(1)}
			write(t, tx, `INSERT INTO outbox(id,kind,caused_by_event,payload_json,state,attempts,created_at,dispatched_at,done_at,result_event_id)
 VALUES(?,'send_notification',?,?,'done',1,?,?,?,?)`, command, id(1), encoded(t, payload),
				historyEnded, historyEnded, historyEnded, finished)
		}
	}
	must(t, tx.Commit())
}

// pagesRead returns the database pages call reads through db, whose pool holds
// one connection.
func pagesRead(t *testing.T, db *sql.DB, call func()) int {
	t.Helper()
	pageCounters(t, db, true)
	call()
	return pageCounters(t, db, false)
}

// pageCounters sums the connection's page-cache hits and misses, zeroing both
// when reset is set.
func pageCounters(t *testing.T, db *sql.DB, reset bool) int {
	t.Helper()
	conn, err := db.Conn(t.Context())
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	total := 0
	must(t, conn.Raw(func(driverConn any) error {
		status, ok := driverConn.(sqlite.DBStatus)
		if !ok {
			return errors.New("the driver connection reports no page counters")
		}
		for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
			current, _, err := status.Status(op, reset)
			if err != nil {
				return err
			}
			total += current
		}
		return nil
	}))
	return total
}

// requireFlat fails when a pass over the long history reads more than
// pageSlack pages beyond the same pass over an empty one.
func requireFlat(t *testing.T, pass string, empty, long int) {
	t.Helper()
	t.Logf("%s: %d pages over an empty outbox, %d over %d ended runs", pass, empty, long, historyRuns)
	if long > empty+pageSlack {
		t.Fatalf("%s reads %d pages over %d ended runs, %d over none: its cost grows with the history",
			pass, long, historyRuns, empty)
	}
}

// An idle notification pass, and one that holds a due alert under the rate
// limit, as every pass does until the interval has passed (no_runnable_account,
// since task 15686 the one alert the chat sink takes), read about as many
// pages over a long history of sent notifications and ended jobs as over none:
// the rate limit's last sends and the due rows are found without reading every
// command ever sent.
func TestNotificationPassCostDoesNotGrowWithHistory(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 600
	s := f.notifier(t)
	raise := func(subject string) {
		must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, subject))
	}
	s.pass(t, 0)
	idleEmpty := pagesRead(t, f.db, func() { s.pass(t, time.Second) })
	raise("first")
	s.pass(t, 2*time.Second)
	raise("second")
	s.pass(t, 3*time.Second)
	heldEmpty := pagesRead(t, f.db, func() { s.pass(t, 4*time.Second) })
	want(t, len(s.out.sent), 1)
	s.pass(t, 602*time.Second)
	want(t, len(s.out.sent), 2)

	f.seedHistory(t)
	s.pass(t, 603*time.Second)
	idleLong := pagesRead(t, f.db, func() { s.pass(t, 604*time.Second) })
	raise("third")
	s.pass(t, 605*time.Second)
	heldLong := pagesRead(t, f.db, func() { s.pass(t, 606*time.Second) })
	want(t, len(s.out.sent), 2)
	s.pass(t, 1202*time.Second)
	want(t, len(s.out.sent), 3)

	requireFlat(t, "an idle notification pass", idleEmpty, idleLong)
	requireFlat(t, "a notification pass that holds a due alert", heldEmpty, heldLong)
}

// A restarted daemon over a long history still holds a due alert until the
// interval after the last alert sent before the restart has passed, and the
// history's old sends hold nothing.
func TestRestartedNotifierKeepsTheRateLimitOverALongHistory(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 600
	f.seedHistory(t)
	before := f.notifier(t)
	must(t, before.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "first"))
	before.pass(t, 0)
	want(t, len(before.out.sent), 1)

	after := f.notifier(t)
	must(t, after.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "second"))
	after.pass(t, 599*time.Second)
	want(t, len(after.out.sent), 0)
	after.pass(t, 600*time.Second)
	want(t, len(after.out.sent), 1)
	want(t, after.out.sent[0].Kind, contract.NotificationTemplateAlert)
}

// An idle job dispatch pass and an idle maintenance pass read about as many
// pages over a long history of ended commands as over none.
func TestIdleDispatchAndMaintenancePassCostDoesNotGrowWithHistory(t *testing.T) {
	f := setup(t)
	s := f.notifier(t)
	now := instant(minute).Add(time.Hour)
	due, err := store.CanonicalTS(now.Format(time.RFC3339Nano))
	must(t, err)
	nothingDue := func(cmd contract.CommandRecord, _ int64) error {
		t.Errorf("an idle pass sent command %s", cmd.ID)
		return nil
	}
	dispatchPass := func() {
		must(t, dispatch.Once(t.Context(), f.db, due, 100, s.e.ClaimCommandAttempt, nothingDue))
	}
	maintenance := dispatch.NewMaintenance(f.db, s.e, nil, func() time.Time { return now })
	maintenancePass := func() { must(t, maintenance.Once(t.Context())) }

	dispatchPass()
	maintenancePass()
	dispatchEmpty := pagesRead(t, f.db, dispatchPass)
	maintenanceEmpty := pagesRead(t, f.db, maintenancePass)

	f.seedHistory(t)
	dispatchPass()
	maintenancePass()
	dispatchLong := pagesRead(t, f.db, dispatchPass)
	maintenanceLong := pagesRead(t, f.db, maintenancePass)

	requireFlat(t, "an idle dispatch pass", dispatchEmpty, dispatchLong)
	requireFlat(t, "an idle maintenance pass", maintenanceEmpty, maintenanceLong)
}
