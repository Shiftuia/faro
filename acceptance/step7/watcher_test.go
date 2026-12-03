package step7_test

import (
	"testing"
)

func (b *lab) establish() {
	b.t.Helper()
	b.start()
	b.next(events)
	b.stop()
}
func transition(t *testing.T, n, seq int) object {
	e := wireFile(t, "transition")
	e["lease_id"], e["session_id"], e["event_id"], e["seq"], e["instance_id"] = id(n), old, id(seq+200), seq, instance
	e["payload"].(object)["class"], e["payload"].(object)["tenant"] = "work", "faro"
	return e
}
func (b *lab) poll(n int) *call {
	b.t.Helper()
	return b.nextWhere("long poll of "+id(n), func(c *call) bool {
		return c.req.URL.Path == leasePath(n) && c.req.URL.Query().Get("wait_s") != "" && c.req.URL.Query().Get("wait_s") != "0"
	})
}

func TestWatcherFencesInFlightView(t *testing.T) {
	for _, race := range []string{"same-instance-lower-rev", "same-generation", "lease-replaced", "own-release"} {
		t.Run(race, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("watch-race")
				b.seedView(cmd, 50, "granted", 0, 2)
				b.start()
				c := b.poll(50)
				switch race {
				case "same-instance-lower-rev":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 1))
				case "same-generation":
					b.seedView(cmd, 50, "granted", 0, 5)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 4))
				case "lease-replaced":
					b.seedView(cmd, 51, "granted", 0, 2)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 9))
				case "own-release":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "released", 3))
					b.waitFor("client release", func() bool { return b.projection(cmd) == "ended/3" })
				}
				b.pump()
				equal(t, b.state(cmd), "starting/-")
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 0)
				switch race {
				case "same-instance-lower-rev":
					equal(t, b.cursor(), "0/0")
					equal(t, b.projection(cmd), "held/2")
				case "same-generation":
					b.seedView(cmd, 50, "granted", 0, 5)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 4))
				case "lease-replaced":
					b.seedView(cmd, 51, "granted", 0, 2)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 9))
				case "own-release":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "released", 3))
					b.waitFor("client release", func() bool { return b.projection(cmd) == "ended/3" })
				}
				b.pump()
				equal(t, b.state(cmd), "starting/-")
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 0)
				switch race {
				case "new-generation":
					equal(t, b.projection(cmd), "held/2")
				case "same-generation":
					equal(t, b.projection(cmd), "held/5")
				case "lease-replaced":
					equal(t, value[string](t, b.peer, "SELECT json_extract(broker_ref,'$.lease_id') FROM stage_runs WHERE id=?", *cmd.StageRunID), id(51))
					equal(t, b.projection(cmd), "held/2")
				}
			})
		})
	}
}

func TestWatcherProjectsFutureEnum(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("minor-extension")
		b.seedView(cmd, 50, "granted", 0, 2)
		b.start()
		poll := b.poll(50)
		// Simulate a later minor version. Only the broker's new value is outside the pin.
		v := b.view(cmd, 50, old, "draining", 3)
		v["end_reason"] = "future_reason"
		poll.answer <- reply{code: 200, kind: "application/json", body: encode(t, v)}
		b.waitFor("unknown reason", func() bool { return b.projection(cmd) == "lost/3" })
		equal(t, value[string](t, b.peer, "SELECT json_extract(broker_ref,'$.view.end_reason') FROM stage_runs WHERE id=?", *cmd.StageRunID), "unknown")
		equal(t, value[string](t, b.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "stopping/capacity_lost")
	})
}

func TestWatcherFollowsNewGrant(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("watch-new-grant")
		done := b.handle(cmd)
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		post.json(t, 201, "lease", b.view(cmd, 50, old, "granted", 1))
		b.finished(done, "granted")
		poll := b.poll(50)
		equal(t, poll.req.URL.Query().Get("since_rev"), "1")
		poll.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 2))
		poll = b.poll(50)
		equal(t, poll.req.URL.Query().Get("since_rev"), "2")
		poll.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 3))
		b.waitFor("observed lease loss", func() bool { return b.projection(cmd) == "lost/3" })
		equal(t, value[string](t, b.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "stopping/capacity_lost")
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 1)
	})
}

func TestWatcherKeepsTerminalAccountingInAdapterReference(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("terminal-accounting")
		b.seedView(cmd, 50, "granted", 0, 2)
		b.start()
		poll := b.poll(50)
		view := b.view(cmd, 50, old, "expired", 3)
		view["waited_ms"] = 42
		view["wait_ms_by_reason"] = object{"cpu_capacity": 25, "future_reason": 17}
		view["future_field"] = 1
		poll.answer <- reply{code: 200, kind: "application/json", body: encode(t, view)}
		b.waitFor("terminal projection", func() bool { return b.projection(cmd) == "lost/3" })
		equal(t, value[int](t, b.peer, `SELECT count(*) FROM stage_runs WHERE id=? AND broker_reason='expired'
 AND json_extract(broker_ref,'$.view.waited_ms')=42 AND json_extract(broker_ref,'$.view.wait_ms_by_reason.cpu_capacity')=25
 AND json_extract(broker_ref,'$.view.wait_ms_by_reason.unknown')=17 AND json_type(broker_ref,'$.view.usage')='object'
 AND json_type(broker_ref,'$.view.future_field') IS NULL`, *cmd.StageRunID), 1)
	})
}
