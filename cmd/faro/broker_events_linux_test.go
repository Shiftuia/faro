//go:build linux

package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Shiftuia/faro/store"
	"github.com/godbus/dbus/v5"
)

const (
	pilotBrokerHead = 73
	foreignLease    = "0193a5d0-0001-7000-8000-00000000fa31"
	foreignSession  = "0193a5d0-0001-7000-8000-00000000fa32"
	foreignSlice    = "res-work-L0193a5d000017000800000000000fa31.slice"
)

type pilotBrokerEvent map[string]any

// AC-4 and INV-22 use the pinned metrics and SSE wire shapes. A reader separate
// from the writer checks the cursor, imports and notifications after the last frame.
func TestBrokerStartsAtHeadAndFiltersEvents(t *testing.T) {
	f := newServeFixture(t)
	f.enablePilotBrokerNotifications(t)
	var history []pilotBrokerEvent
	for seq := 1; seq <= pilotBrokerHead; seq++ {
		history = append(history, pilotThrottle(seq, foreignLease, foreignSession))
	}
	history[4] = pilotGPUEvent(5)
	// Even a relevant health warning from before Faro's first cursor is historical.
	history[7] = pilotStall(8)

	afterHead := []pilotBrokerEvent{
		pilotThrottle(74, foreignLease, foreignSession),
		pilotGPUEvent(75),
		pilotThrottle(76, testHostresLease, testHostresSession),
		pilotStall(77),
		pilotEnforcement(78, "set_property", foreignSlice),
		pilotEnforcement(79, "set_property", testSlice),
		pilotEnforcement(80, "start_unit", foreignSlice),
		pilotEnforcement(81, "stop_unit", foreignSlice),
		pilotEnforcement(82, "read_cgroup", foreignSlice),
	}
	last := afterHead[len(afterHead)-1]["seq"].(int)
	first := make(chan int, 1)
	resumed := make(chan int, 1)
	releaseFrames := make(chan struct{})
	startRound2BrokerWithFeed(t, f.path("hostres.sock"), ptr(pilotBrokerHead), func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		controller := http.NewResponseController(w)
		_ = controller.Flush()
		if since >= last {
			select {
			case resumed <- since:
			default:
			}
			<-r.Context().Done()
			return
		}
		select {
		case first <- since:
		default:
		}
		if since > 0 && r.URL.Query().Get("instance") != testInstance {
			t.Error("SSE resume omitted the committed broker instance")
		}
		for _, event := range history {
			if event["seq"].(int) > since {
				if !pilotWriteEvent(t, w, event) {
					return
				}
			}
		}
		_ = controller.Flush()
		select {
		case <-releaseFrames:
		case <-r.Context().Done():
			return
		}
		for _, event := range afterHead {
			if event["seq"].(int) > since && !pilotWriteEvent(t, w, event) {
				return
			}
		}
	})

	bin := buildRound2Faro(t, f.root)
	installRound2Podman(t, f.root)
	startedUnit := make(chan struct{}, 1)
	allowUnit := make(chan struct{})
	defer close(allowUnit)
	manager := &fakeUserManager{}
	run := f.launchUnit(t, manager, bin)
	manager.start = func(name string, props map[string]dbus.Variant) *dbus.Error {
		select {
		case startedUnit <- struct{}{}:
		default:
		}
		<-allowUnit
		return run(name, props)
	}
	startFixtureBus(t, f.path("bus"), manager)
	f.start(t, bin)
	client := round2Client(t, f.path("api/faro.sock"))
	round2Poll(t, "pilot broker composition", func() bool {
		status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})
	select {
	case since := <-first:
		if since != pilotBrokerHead {
			t.Errorf("first SSE cursor = %d, want broker head %d (73 historical events)", since, pilotBrokerHead)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("no initial SSE request: %s", readOptional(f.path("faro.log")))
	}

	db, err := store.OpenReader(t.Context(), f.path("data/faro.db"))
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, db.Close()) })
	round2Poll(t, "persisted head cursor", func() bool {
		var cursor int
		return db.QueryRowContext(t.Context(), "SELECT seq FROM broker_cursor WHERE host_id='fixture-host'").Scan(&cursor) == nil && cursor == pilotBrokerHead
	})

	pilotSubmit(t, client)
	select {
	case <-startedUnit:
	case <-time.After(8 * time.Second):
		t.Fatalf("Faro did not acquire the lease used for the live warning: %s", readOptional(f.path("faro.log")))
	}
	close(releaseFrames)
	select {
	case since := <-resumed:
		if since != last {
			t.Errorf("reconnect cursor = %d, want last observed frame %d", since, last)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("Faro did not commit and resume through the final ignored event: %s", readOptional(f.path("faro.log")))
	}
	pilotCheckBrokerImports(t, db, []int{76, 77, 79})
}

// AC-4 exercises the production reconnect after the broker stream drops while
// Faro holds a lease. The resumed stream only delivers the warning after a
// separate reader observes the run's committed settlement and Faro restarts.
func TestBrokerReconnectImportsSettledLease(t *testing.T) {
	f := newServeFixture(t)
	f.enablePilotBrokerNotifications(t)
	initial := make(chan struct{}, 1)
	disconnect := make(chan struct{})
	resume := make(chan struct{}, 1)
	replay := make(chan struct{})
	committed := make(chan struct{}, 1)
	stream := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		switch r.URL.Query().Get("since") {
		case "73":
			pilotSignal(initial)
			select {
			case <-disconnect:
				pilotWriteEvent(t, w, pilotGPUEvent(74))
			case <-r.Context().Done():
			}
		case "74":
			pilotSignal(resume)
			select {
			case <-replay:
				pilotWriteEvent(t, w, pilotThrottle(75, testHostresLease, testHostresSession))
				pilotWriteEvent(t, w, pilotEnforcement(76, "set_property", testSlice))
				pilotWriteEvent(t, w, pilotThrottle(77, foreignLease, foreignSession))
			case <-r.Context().Done():
			}
		case "77":
			pilotSignal(committed)
			<-r.Context().Done()
		default:
			t.Errorf("unexpected reconnect cursor %q", r.URL.Query().Get("since"))
		}
	}
	held := make(chan struct{}, 1)
	finish := make(chan struct{}, 1)
	defer pilotSignal(finish)
	client, bin, stop := startPilotResearchWithFeed(t, f, ptr(pilotBrokerHead), stream, func(manager *fakeUserManager, _ string) {
		start := manager.start
		manager.start = func(name string, props map[string]dbus.Variant) *dbus.Error {
			pilotSignal(held)
			<-finish
			return start(name, props)
		}
	})
	pilotAwaitBrokerStep(t, initial, "initial stream")
	task := pilotSubmit(t, client)
	pilotAwaitBrokerStep(t, held, "held Faro lease")
	close(disconnect)
	pilotAwaitBrokerStep(t, resume, "reconnect from committed cursor")
	pilotSignal(finish)
	pilotSucceededWorkspace(t, f, client, task)

	db, err := store.OpenReader(t.Context(), f.path("data/faro.db"))
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, db.Close()) })
	round2Poll(t, "committed settlement of Faro's lease", func() bool {
		var settled bool
		err := db.QueryRowContext(t.Context(), `SELECT broker_settled FROM stage_runs
			WHERE task_id=? AND attempt=1 AND stage='execute' AND broker_ref IS NOT NULL`, task).Scan(&settled)
		return err == nil && settled
	})
	stop()
	f.start(t, bin)
	pilotAwaitBrokerStep(t, resume, "fresh daemon to resume the same cursor")
	close(replay)
	pilotAwaitBrokerStep(t, committed, "durable cursor beyond delayed warnings")
	pilotCheckBrokerImports(t, db, []int{75, 76})
}

func (f serveFixture) enablePilotBrokerNotifications(t *testing.T) {
	t.Helper()
	// Nothing listens at the webhook: the commands are what this test reads.
	round2Must(t, os.WriteFile(f.path("unused-webhook"), []byte("http://127.0.0.1:9/unused\n"), 0600))
	f.changePilotConfig(t, func(cfg map[string]any) {
		notify := cfg["notify"].(map[string]any)
		notify["target"] = "fixture"
		notify["discord"] = map[string]any{"webhook_url_file": f.path("unused-webhook")}
	})
}

func pilotSignal(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func pilotAwaitBrokerStep(t *testing.T, signal <-chan struct{}, step string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for %s", step)
	}
}

func pilotCheckBrokerImports(t *testing.T, db *sql.DB, want []int) {
	t.Helper()
	got := pilotBrokerSequences(t, db, `SELECT json_extract(payload_json,'$.event.seq') FROM events
		WHERE kind='broker.event_imported' ORDER BY seq`)
	if !slices.Equal(got, want) {
		t.Errorf("imported broker sequences = %v, want %v", got, want)
	}
	got = pilotBrokerSequences(t, db, `SELECT json_extract(e.payload_json,'$.event.seq') FROM outbox o
		JOIN events e ON e.id=o.caused_by_event WHERE e.kind='broker.event_imported'
		AND o.kind='send_notification' ORDER BY e.seq`)
	if !slices.Equal(got, want) {
		t.Errorf("broker notification sequences = %v, want %v", got, want)
	}
}

func pilotBrokerSequences(t *testing.T, db *sql.DB, query string) []int {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	round2Must(t, err)
	defer func() { round2Must(t, rows.Close()) }()
	var got []int
	for rows.Next() {
		var seq int
		round2Must(t, rows.Scan(&seq))
		got = append(got, seq)
	}
	round2Must(t, rows.Err())
	return got
}

func pilotWriteEvent(t *testing.T, w http.ResponseWriter, event pilotBrokerEvent) bool {
	t.Helper()
	raw := round2JSON(t, event)
	_, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event["seq"], raw)
	return err == nil
}

func pilotEvent(seq int, kind, severity string, payload map[string]any) pilotBrokerEvent {
	return pilotBrokerEvent{
		"seq": seq, "event_id": fmt.Sprintf("0193a5d0-0001-7000-8000-%012x", seq),
		"kind": kind, "severity": severity, "instance_id": testInstance, "host_id": "fixture-host",
		"at": testBrokerTime, "payload": payload,
	}
}

func pilotThrottle(seq int, lease, session string) pilotBrokerEvent {
	event := pilotEvent(seq, "lease_mem_throttled", "warning", map[string]any{
		"mem_high_events": 14, "mem_max_events": 0, "mem_oom_kills": 0, "mem_high_mib": 2048, "mem_current_bytes": 2147483648,
	})
	event["lease_id"], event["session_id"] = lease, session
	return event
}

func pilotGPUEvent(seq int) pilotBrokerEvent {
	return pilotEvent(seq, "gpu_unleased_detected", "alert", map[string]any{"holders": []map[string]any{{
		"pid": 4312, "comm": "video-worker", "cgroup": "/user.slice/video.scope", "active": true, "first_seen": testBrokerTime,
	}}})
}

func pilotStall(seq int) pilotBrokerEvent {
	return pilotEvent(seq, "writer_stall", "warning", map[string]any{"stall_ms": 1700, "sessions_extended": 1})
}

func pilotEnforcement(seq int, operation, unit string) pilotBrokerEvent {
	return pilotEvent(seq, "enforcement_error", "alert", map[string]any{
		"operation": operation, "unit": unit, "dbus_error": "org.freedesktop.DBus.Error.Failed",
	})
}
