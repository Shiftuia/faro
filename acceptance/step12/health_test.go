package step12_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

// TestHealthReport pins AC-8: the database block counts events and
// names the last seq; the engine block carries the host's lag, the due outbox
// rows with the age of the oldest, and the next deadline; the broker, runner
// and disk blocks are the host's facts passed through; the switches block
// shows the effective pause and agent slots.
func TestHealthReport(t *testing.T) {
	f := setup(t)
	f.failureGate(t, 12) // its deadline is gateTime, the next wake-up
	f.maint(t, 80, "pending", 0)
	write(t, f.db, `INSERT INTO outbox(id,kind,state,attempts,caused_by_event,payload_json,created_at,not_before)
 VALUES(?,'send_notification','pending',0,?,'{}',?,?)`, id(82), id(1), epoch, "2026-11-26T09:00:00.000000000Z")
	h := f.reads(at(minute))
	doc := read(t, h, "/v1/health", schemaHealth)

	want(t, doc["schema"], any("faro.api.v1.health"))
	want(t, doc["status"], any("green"))
	want(t, doc["checked_at"], any(minute))
	want(t, doc["revision"], any(string(commitSHA())))
	db := doc["db"].(object)
	want(t, db["ok"], any(true))
	migrations, err := filepath.Glob("../../db/migrations/*.sql")
	must(t, err)
	want(t, integer(t, db["schema_version"]), len(migrations)) // numbered 0001.. without a gap (step1)
	want(t, integer(t, db["event_count"]), total(t, f, "events"))
	want(t, integer(t, db["last_seq"]), scalar[int](t, f.peer, "SELECT max(seq) FROM events"))

	eng := doc["engine"].(object)
	want(t, integer(t, eng["lag_ms"]), 7)
	want(t, integer(t, eng["outbox_due"]), 1)
	want(t, integer(t, eng["outbox_oldest_due_s"]), 60)
	want(t, eng["next_deadline_at"], any(gateTime))

	b := doc["broker"].(object)
	want(t, b["reachable"], any(true))
	want(t, b["compatible"], any(true))
	want(t, b["health"], any("ok"))
	want(t, b["since"], any(epoch))
	want(t, b["detail"], nil)
	want(t, encoded(t, doc["runners"]), encoded(t, []object{{"cli": "subscription", "version": "2.1.322", "fixture_tested": true}}))
	want(t, integer(t, doc["disk"].(object)["run_root_free_mib"]), 1234)
	want(t, encoded(t, doc["switches"]), encoded(t, object{"paused": false, "draining": false, "agent_slots": f.cfg.Limits.AgentSlots}))
	// Task 25576 AC-1: no stage run is starting, running or stopping.
	want(t, integer(t, doc["running_runs"]), 0)
	want(t, encoded(t, doc["open_alerts"]), "[]")
	want(t, integer(t, doc["broker_warnings_24h"]), 0)
	want(t, encoded(t, doc["maintenance"]), encoded(t, object{"last_gc_at": nil, "last_backup_at": nil}))
	// Task 22491 AC-1: the config block is the daemon's, passed through as it reported it.
	want(t, encoded(t, doc["config"]), encoded(t, object{
		"live_sha256": strings.Repeat("a", 64),
		"last_read": object{
			"sha256": strings.Repeat("b", 64), "at": epoch, "outcome": "needs_restart",
			"restart_fields": []string{"server.unix_socket"}, "error": nil,
		},
	}))

	operatorSwitch(t, f.db, 50, "pause", 1, epoch, nil)
	operatorSwitch(t, f.db, 51, "agent_slots", 1, epoch, nil)
	sw := read(t, h, "/v1/health", schemaHealth)["switches"]
	want(t, encoded(t, sw), encoded(t, object{"paused": true, "draining": true, "agent_slots": 1}))
	// Task 25576 AC-1: the halt is paused but not the drain.
	operatorSwitch(t, f.db, 52, "pause", 2, epoch, nil)
	sw = read(t, h, "/v1/health", schemaHealth)["switches"]
	want(t, encoded(t, sw), encoded(t, object{"paused": true, "draining": false, "agent_slots": 1}))
}

// TestHealthIdleDatabase pins AC-8: with nothing due the engine block has
// null age and null deadline.
func TestHealthIdleDatabase(t *testing.T) {
	f := setup(t)
	eng := read(t, f.reads(at(minute)), "/v1/health", schemaHealth)["engine"].(object)
	want(t, integer(t, eng["outbox_due"]), 0)
	want(t, eng["outbox_oldest_due_s"], nil)
	want(t, eng["next_deadline_at"], nil)
}

// TestHealthAlertsStatusAndWarnings pins AC-8 and R-4: any open alert makes
// the report yellow and lists it, clearing it makes it green again, an
// incompatible broker makes it red, and broker warnings of the last 24 hours
// are counted but never colour the status.
func TestHealthAlertsStatusAndWarnings(t *testing.T) {
	f := setup(t)
	now := instant("2026-11-27T12:00:00.000000000Z")
	e := f.engine(func() time.Time { return instant(epoch) })
	h := f.reads(func() time.Time { return now })

	imported := example[contract.EventRecord](t, "event.broker-event-imported").Payload
	for i, ts := range []string{"2026-11-26T11:59:59.999999999Z", "2026-11-26T12:00:00.000000001Z", "2026-11-27T11:00:00.000000000Z"} {
		write(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'broker.event_imported','system','faro',?)",
			id(6000+i), ts, encoded(t, imported))
	}
	doc := read(t, h, "/v1/health", schemaHealth)
	want(t, doc["status"], any("green"))
	want(t, integer(t, doc["broker_warnings_24h"]), 2)

	must(t, e.RaiseAlert(t.Context(), contract.AlertKindEngineLag, "writer behind"))
	doc = read(t, h, "/v1/health", schemaHealth)
	want(t, doc["status"], any("yellow"))
	alerts := list(t, doc["open_alerts"])
	want(t, len(alerts), 1)
	a := alerts[0].(object)
	want(t, a["kind"], any("engine_lag"))
	want(t, a["subject"], any("writer behind"))
	detail, present := a["detail"]
	want(t, present, true)
	want(t, detail, nil)
	want(t, a["severity"], any("alert"))
	want(t, a["raised_at"], any(epoch))

	must(t, e.ClearAlert(t.Context(), contract.AlertKindEngineLag, "writer behind"))
	doc = read(t, h, "/v1/health", schemaHealth)
	want(t, doc["status"], any("green"))
	want(t, encoded(t, doc["open_alerts"]), "[]")

	red := f.reads(func() time.Time { return now }, func(d *api.ReadDeps) {
		inner := d.Host
		d.Host = func(ctx context.Context) (api.HostFacts, error) {
			facts, err := inner(ctx)
			facts.Broker.Compatible = false
			return facts, err
		}
	})
	want(t, read(t, red, "/v1/health", schemaHealth)["status"], any("red"))
}

// TestHealthMaintenanceTimes pins AC-8: the last successful GC and backup are
// the time of the latest successful report of that kind; a failed report, and
// none counts.
func TestHealthMaintenanceTimes(t *testing.T) {
	f := setup(t)
	gc := example[contract.EventRecord](t, "event.command-finished-gc").Payload
	insert := func(n int, ts string, ok bool) {
		p := object{}
		for k, v := range gc {
			p[k] = v
		}
		p["ok"] = ok
		if !ok {
			p["result"], p["error"] = nil, object{"code": "unavailable", "retryable": true, "detail": "offline"}
		}
		write(t, f.db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,causation_kind,causation_id,causation_attempt,payload_json)
 VALUES(?,?,'command.finished','system','worker','command',?,?,?)`, id(7100+n), ts, id(80), n, encoded(t, p))
	}
	insert(1, minute, true)
	insert(2, "2026-11-26T00:02:00.000000000Z", true)
	insert(3, "2026-11-26T00:03:00.000000000Z", false)
	doc := read(t, f.reads(at("2026-11-26T01:00:00.000000000Z")), "/v1/health", schemaHealth)
	want(t, encoded(t, doc["maintenance"]), encoded(t, object{"last_gc_at": "2026-11-26T00:02:00.000000000Z", "last_backup_at": nil}))
}

// TestHealthHostFailure pins AC-8 and INV-3: when the host facts cannot be
// read the report is not served from guesses; it is a typed internal error.
// INV-3
func TestHealthHostFailure(t *testing.T) {
	f := setup(t)
	h := f.reads(at(minute), func(d *api.ReadDeps) {
		d.Host = func(context.Context) (api.HostFacts, error) { return api.HostFacts{}, errHost }
	})
	refuse(t, h, "/v1/health", "", http.StatusInternalServerError, "internal")
}

var errHost = errors.New("host facts unavailable")
