//go:build linux

package main

import (
	"fmt"
	"net/http"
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
)

type pilotBrokerEvent map[string]any

// AC-4 and INV-22 use the pinned metrics and SSE wire shapes. A reader separate
// from the writer checks the cursor, imports and notifications after the last frame.
func TestPilotBrokerStartsAtHeadAndFiltersEvents(t *testing.T) {
	f := newServeFixture(t)
	f.changePilotConfig(t, func(cfg map[string]any) {
		cfg["notify"].(map[string]any)["discord"] = map[string]any{
			"webhook_url_file": f.path("unused-webhook"), "default_target": "fixture",
		}
	})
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
		pilotThrottle(78, foreignLease, foreignSession),
	}
	first := make(chan int, 1)
	resumed := make(chan int, 1)
	releaseFrames := make(chan struct{})
	startRound2BrokerWithFeed(t, f.path("hostres.sock"), ptr(pilotBrokerHead), func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		controller := http.NewResponseController(w)
		_ = controller.Flush()
		if since >= 78 {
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
		if since != 78 {
			t.Errorf("reconnect cursor = %d, want last observed frame 78", since)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("Faro did not commit and resume through the final ignored event: %s", readOptional(f.path("faro.log")))
	}
	var got []int
	rows, err := db.QueryContext(t.Context(), `SELECT json_extract(payload_json,'$.event.seq') FROM events
		WHERE kind='broker.event_imported' ORDER BY seq`)
	round2Must(t, err)
	defer func() { round2Must(t, rows.Close()) }()
	for rows.Next() {
		var seq int
		round2Must(t, rows.Scan(&seq))
		got = append(got, seq)
	}
	round2Must(t, rows.Err())
	if len(got) != 2 || got[0] != 76 || got[1] != 77 {
		t.Errorf("imported broker sequences = %v, want only Faro's lease warning and host health [76 77]", got)
	}
	var notifications int
	round2Must(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.caused_by_event
		WHERE e.kind='broker.event_imported' AND o.kind='send_notification'`).Scan(&notifications))
	if notifications != 2 {
		t.Errorf("broker notification commands = %d, want 2", notifications)
	}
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
