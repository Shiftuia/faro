package step7_test

import (
	"io"
	"testing"
)

func event(seq, n int, kind, severity string, payload object) object {
	return object{"host_id": host, "instance_id": instance, "at": stamp, "event_id": id(n), "seq": seq, "kind": kind, "severity": severity, "payload": payload}
}
func warning(seq int) object {
	return event(seq, 71, "writer_stall", "warning", object{"stall_ms": 1700, "sessions_extended": 1})
}
func alert(seq int) object {
	return event(seq, 72, "enforcement_error", "alert", object{
		"operation": "list_units", "unit": "res.slice", "dbus_error": "org.freedesktop.DBus.Error.NoReply",
	})
}
func info(seq int) object {
	return event(seq, 73, "gpu_unleased_cleared", "info", object{"holders": []any{}})
}
func (b *lab) imports() int {
	return value[int](b.t, b.peer, "SELECT count(*) FROM events WHERE kind='broker.event_imported'")
}
func (b *lab) notifications() int {
	return value[int](b.t, b.peer, `SELECT count(*) FROM outbox n JOIN events e ON e.id=n.caused_by_event
 WHERE e.kind='broker.event_imported' AND n.kind='send_notification' AND json_extract(n.payload_json,'$.about_event_id')=e.id`)
}

// INV-22
func TestSubscriberCursorAndImport(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		stream := b.next(events)
		stream.stream(t, warning(1), alert(2), info(3))
		b.waitFor("info cursor", func() bool { return b.cursor() == "0/3" })
		equal(t, b.imports(), 2)
		equal(t, b.notifications(), 2)
		for _, tc := range []struct {
			n   int
			sev string
		}{{71, "warning"}, {72, "alert"}} {
			equal(t, value[int](t, b.peer, `SELECT count(*) FROM events WHERE kind='broker.event_imported' AND idempotency_key=?
 AND json_extract(payload_json,'$.event.host_id')=? AND json_extract(payload_json,'$.event.event_id')=? AND json_extract(payload_json,'$.event.severity')=?`, "broker:"+host+":"+id(tc.n), host, id(tc.n), tc.sev), 1)
		}
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE cleared_event_id IS NULL"), 0)
		b.stop()
		// A higher broker head on restart must not overwrite the persisted cursor.
		head := 99
		b.lastEventSeq = &head
		b.start()
		stream = b.next(events)
		equal(t, stream.req.URL.Query().Get("since"), "3")
		equal(t, stream.req.URL.Query().Get("instance"), instance)
		// A restored history reassigns seqs while preserving event identities.
		nextInstance := id(20)
		b.status["instance_id"], b.health["instance_id"] = nextInstance, nextInstance
		stream.json(t, 410, "error", object{"code": "cursor_unknown", "message": "restored"})
		restored := b.next(events)
		equal(t, restored.req.URL.Query().Get("since"), "0")
		equal(t, b.cursor(), "1/0")
		w, a, i := warning(4), alert(5), info(6)
		for _, e := range []object{w, a, i} {
			e["instance_id"] = nextInstance
		}
		restored.stream(t, w, a, i)
		b.waitFor("replayed stream", func() bool { return b.cursor() == "1/6" })
		equal(t, b.imports(), 2)
		equal(t, b.notifications(), 2)
		resumed := b.next(events)
		equal(t, resumed.req.URL.Query().Get("since"), "6")
		equal(t, resumed.req.URL.Query().Get("instance"), nextInstance)
	})
}
func TestSubscriberFencesAndRollback(t *testing.T) {
	for _, race := range []string{"instance", "seq", "cursor-abort", "notification-abort"} {
		t.Run(race, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.seedCursor(0, 2)
				b.start()
				stream := b.next(events)
				equal(t, stream.req.URL.Query().Get("since"), "2")
				switch race {
				case "instance":
					exec(t, b.peer, "UPDATE broker_cursor SET instance_id=? WHERE host_id=?", id(81), host)
				case "seq":
					exec(t, b.peer, "UPDATE broker_cursor SET seq=3 WHERE host_id=?", host)
				case "cursor-abort":
					exec(t, b.peer, "CREATE TRIGGER break_import BEFORE UPDATE OF seq ON broker_cursor BEGIN SELECT RAISE(ABORT,'injected cursor failure'); END")
				case "notification-abort":
					exec(t, b.peer, `CREATE TRIGGER break_import BEFORE INSERT ON outbox WHEN NEW.kind='send_notification'
 BEGIN SELECT RAISE(ABORT,'injected notification failure'); END`)
				}
				before := b.cursor()
				frame := warning(3)
				if race == "seq" {
					// A/2 opened the stream, another writer committed A/3, and the
					// stale stream delivers B/4. Neither half of A/3 may move.
					frame = warning(4)
					frame["instance_id"] = id(82)
				}
				stream.stream(t, frame)
				b.pump()
				equal(t, b.cursor(), before)
				equal(t, b.imports(), 0)
				equal(t, b.notifications(), 0)
				if race == "instance" {
					equal(t, value[string](t, b.peer, "SELECT instance_id FROM broker_cursor"), id(81))
				}
				if race == "seq" {
					equal(t, value[string](t, b.peer, "SELECT instance_id FROM broker_cursor"), instance)
				}
				if race == "notification-abort" || race == "cursor-abort" {
					b.stop()
					exec(t, b.peer, "DROP TRIGGER break_import")
					b.start()
					replay := b.next(events)
					equal(t, replay.req.URL.Query().Get("since"), "2")
					replay.stream(t, warning(3))
					b.waitFor("atomic import", func() bool { return b.cursor() == "0/3" })
					equal(t, b.imports(), 1)
					equal(t, b.notifications(), 1)
				}
			})
		})
	}
}
func TestOpenStreamAcrossBrokerRestart(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.seedCursor(0, 2)
		// This database retained event 2, written by the previous daemon.
		restarted := id(21)
		b.health["instance_id"], b.status["instance_id"] = restarted, restarted
		b.start()
		stream := b.next(events)
		equal(t, stream.req.URL.Query().Get("instance"), instance)
		equal(t, stream.req.URL.Query().Get("since"), "2")
		w := warning(3)
		w["instance_id"] = restarted
		frame := frames(t, w)
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close(); _ = writer.Close() }()
		stream.answer <- reply{code: 200, kind: "text/event-stream", stream: reader}
		go func() { _, _ = io.WriteString(writer, frame) }()
		b.waitFor("new instance cursor before stream EOF", func() bool { return b.cursor() == "0/3" })
		equal(t, value[string](t, b.peer, "SELECT instance_id FROM broker_cursor WHERE host_id=?", host), restarted)
		equal(t, b.imports(), 1)
		equal(t, b.notifications(), 1)
		must(t, writer.Close())
		resumed := b.next(events)
		equal(t, resumed.req.URL.Query().Get("since"), "3")
		equal(t, resumed.req.URL.Query().Get("instance"), restarted)
	})
}
