package step7_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	"modernc.org/sqlite"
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
func TestSSEFetchesLeaseView(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed_get_%t", fail), func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("lease-trigger")
				b.seedView(cmd, 50, "queued", 0, 2)
				before := value[string](t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *cmd.StageRunID)
				b.start()
				poll := b.poll(50)
				equal(t, poll.req.URL.Query().Get("since_rev"), "2")
				b.next(events).stream(t, transition(t, 50, 1))
				b.pump()
				var trigger *call
				for _, c := range b.calls {
					if !c.taken && c.req.URL.Path == leasePath(50) && c.req.Context().Err() == nil {
						c.taken = true
						trigger = c
						break
					}
				}
				if trigger == nil {
					t.Fatal("SSE transition did not trigger a GET before the clock advanced")
				}
				equal(t, trigger.req.Header.Get("Authorization"), "Bearer "+secret)
				v := b.view(cmd, 50, old, "draining", 4)
				v["confirmed_at"] = stamp
				if fail {
					trigger.recovering(t)
					b.pump()
					equal(t, value[string](t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *cmd.StageRunID), before)
					equal(t, b.state(cmd), "starting/-")
					if poll.req.Context().Err() != nil {
						poll = b.poll(50)
					}
					poll.json(t, 200, "lease", v)
				} else {
					trigger.json(t, 200, "lease", v)
				}
				b.waitFor("fetched projection", func() bool { return b.projection(cmd) == "draining/4" })
				equal(t, value[int](t, b.peer, `SELECT count(*) FROM stage_runs WHERE id=? AND state='stopping' AND stop_cause='lease_lost'
 AND lease_gen=0 AND json_extract(lease_json,'$.end_reason')='session_expired' AND json_extract(lease_json,'$.confirmed')=1
 AND json_type(lease_json,'$.grant') IS NULL`, *cmd.StageRunID), 1)
				equal(t, value[int](t, b.peer, `SELECT count(*) FROM events e JOIN outbox o ON o.caused_by_event=e.id
 WHERE e.stage_run_id=? AND e.kind='stage_run.lease_observed' AND e.idempotency_key=?
 AND o.kind='stop_job' AND json_extract(o.payload_json,'$.cause')='lease_lost'`, *cmd.StageRunID, "lease:0:"+id(50)+":4"), 1)
				if !fail && poll.req.Context().Err() == nil {
					// Old poll completes after the newer GET has committed. Its duplicate cannot produce another stop.
					poll.json(t, 200, "lease", v)
					b.pump()
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", *cmd.StageRunID), 1)
				}
			})
		})
	}
}
func TestWatcherFencesInFlightView(t *testing.T) {
	for _, race := range []string{"new-generation", "same-generation", "lease-replaced", "own-release"} {
		t.Run(race, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("watch-race")
				b.seedView(cmd, 50, "granted", 0, 2)
				b.start()
				c := b.poll(50)
				switch race {
				case "new-generation":
					exec(t, b.peer, "UPDATE hostres_cursor SET history_gen=1,seq=0 WHERE host_id=?", host)
					// The row still carries generation zero. Comparing against the row alone accepts the late view.
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 99))
				case "same-generation":
					b.seedView(cmd, 50, "granted", 0, 5)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 4))
				case "lease-replaced":
					b.seedView(cmd, 51, "granted", 0, 2)
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 9))
				case "own-release":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "released", 3))
					b.waitFor("client release", func() bool { return b.projection(cmd) == "released/3" })
				}
				b.pump()
				equal(t, b.state(cmd), "starting/-")
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 0)
				switch race {
				case "new-generation":
					equal(t, b.projection(cmd), "granted/2")
				case "same-generation":
					equal(t, b.projection(cmd), "granted/5")
				case "lease-replaced":
					equal(t, value[string](t, b.peer, "SELECT hostres_lease_id FROM stage_runs WHERE id=?", *cmd.StageRunID), id(51))
					equal(t, b.projection(cmd), "granted/2")
				}
			})
		})
	}
}

func TestHistoryResetTriggers(t *testing.T) {
	for _, why := range []string{"lower-revision", "recorded-404", "cursor-410"} {
		t.Run(why, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare(why)
				b.seedView(cmd, 50, "granted", 0, 7)
				exec(t, b.peer, "UPDATE hostres_cursor SET seq=21 WHERE host_id=?", host)
				b.start()
				stream, poll := b.next(events), b.poll(50)
				equal(t, stream.req.URL.Query().Get("since"), "21")
				equal(t, stream.req.URL.Query().Get("instance"), instance)
				b.trapStatus = true
				switch why {
				case "lower-revision":
					poll.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 1))
				case "recorded-404":
					poll.unknown(t)
				case "cursor-410":
					stream.json(t, 410, "error", object{"code": "cursor_unknown", "message": "restored"})
				}
				// Collect both independent rescan reads without constraining their order.
				needed := map[string]bool{"/v1/status": true, leasePath(50): true}
				for len(needed) > 0 {
					c := b.nextWhere("baseline status or lease", func(c *call) bool { return needed[c.req.URL.Path] })
					equal(t, b.cursor(), "1/1/0")
					delete(needed, c.req.URL.Path)
					if c.req.URL.Path == "/v1/status" {
						c.json(t, 200, "status", b.status)
					} else if why == "recorded-404" {
						c.unknown(t)
					} else {
						c.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 1))
					}
				}
				freshStream := b.next(events)
				equal(t, b.cursor(), "1/0/0")
				equal(t, freshStream.req.URL.Query().Get("since"), "0")
				equal(t, value[int](t, b.peer, "SELECT lease_gen FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
				if why == "recorded-404" {
					equal(t, value[string](t, b.peer, "SELECT json_extract(lease_json,'$.state') FROM stage_runs WHERE id=?", *cmd.StageRunID), "unknown")
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND idempotency_key=?", *cmd.StageRunID, "lease:1:"+id(50)+":not_found"), 1)
					equal(t, value[string](t, b.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "stopping/lease_lost")
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 1)
					rows, err := store.New(b.peer).OpenLeases(t.Context())
					must(t, err)
					equal(t, len(rows), 0)
					before := b.count(leasePath(50))
					for range 120 {
						time.Sleep(time.Second)
						b.pump()
					}
					equal(t, b.count(leasePath(50)), before)
				} else {
					equal(t, b.projection(cmd), "granted/1")
				}
				// If a stale call can still deliver a 410 or a lower revision, it must not reset again.
				if why == "cursor-410" {
					poll.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 99))
				} else {
					stream.json(t, 410, "error", object{"code": "cursor_unknown", "message": "old instance"})
				}
				b.pump()
				equal(t, b.cursor(), "1/0/0")
			})
		})
	}
}
func TestRestartFinishesRescan(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		open := b.prepare("open")
		lost := b.prepare("lost")
		ended := b.prepare("terminal")
		b.seedView(open, 50, "granted", 0, 9)
		b.intent(lost, old)
		b.seedView(ended, 52, "expired", 0, 12)
		exec(t, b.peer, "UPDATE stage_runs SET state='failed',failure_class='lease_lost',ended_at=? WHERE id=?", stamp, *ended.StageRunID)
		terminal := value[string](t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *ended.StageRunID)
		// Durable state at the crash point, after ResetHostresHistory committed.
		exec(t, b.peer, "UPDATE hostres_cursor SET seq=0,history_gen=1,rescan_needed=1 WHERE host_id=?", host)
		b.trapStatus = true
		b.guardBaseline = true
		// A terminal holding restored under the *current broker session* may be released.
		// Keep that owner active. The unresolved intent is looked up with the other, retiring secret.

		sf := b.sessions(t)
		sf.Current = session{fresh, nextSecret}
		sf.Retiring = []session{{old, secret}}
		must(t, writeSessions(b, sf))
		var p object
		must(t, json.Unmarshal([]byte(terminal), &p))
		p["session_id"] = fresh
		terminal = encode(t, p)
		exec(t, b.peer, "UPDATE stage_runs SET hostres_session_id=?,lease_json=? WHERE id=?", fresh, terminal, *ended.StageRunID)
		b.status["leases"] = []object{b.view(ended, 52, fresh, "granted", 1), b.view(open, 50, old, "granted", 1)}
		b.start()
		seen := map[string]bool{}
		releasePath := leasePath(52) + "/release"
		failedStatus, failedRelease := false, false
		for len(seen) < 4 {
			c := b.nextWhere("unfinished baseline", func(c *call) bool { return true })
			path := c.req.URL.Path
			equal(t, b.cursor(), "1/1/0")
			equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
			switch path {
			case "/v1/status":
				if !failedStatus {
					failedStatus = true
					c.recovering(t)
					continue
				}
				c.json(t, 200, "status", b.status)
			case lookup():
				b.checkLookup(c, lost)
				c.json(t, 200, "lease", b.view(lost, 51, old, "expired", 3))
			case leasePath(50):
				// A baseline GET may explicitly request zero wait.
				c.json(t, 200, "lease", b.view(open, 50, old, "granted", 1))
			case releasePath:
				var request object
				must(t, json.Unmarshal([]byte(c.body), &request))
				equal(t, request["outcome"], any("abandoned"))
				equal(t, c.req.Header.Get("Authorization"), "Bearer "+nextSecret)
				if !failedRelease {
					failedRelease = true
					c.recovering(t)
					continue
				}
				receipt := wireFile(t, "receipt")
				receipt["lease_id"], receipt["outcome"], receipt["seq"] = id(52), "abandoned", 47
				c.json(t, 200, "release-receipt", receipt)
			default:
				t.Fatalf("unexpected %s before rescan completion", path)
			}
			seen[path] = true
		}
		b.next(events)
		equal(t, b.cursor(), "1/0/0")
		equal(t, b.projection(open), "granted/1")
		equal(t, b.projection(lost), "expired/3")
		b.noLifecycle(lost)
		equal(t, value[string](t, b.peer, "SELECT lease_json FROM stage_runs WHERE id=?", *ended.StageRunID), terminal)
		equal(t, b.count(submit), 0)
	})
}
func writeSessions(b *lab, s sessions) error {
	return os.WriteFile(string(b.cfg.Hostres.SessionsFile), []byte(encode(b.t, s)), 0600)
}

func TestStaleResetSignal(t *testing.T) {
	for _, trigger := range []string{"cursor", "missing", "lower-revision"} {
		t.Run(trigger, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("old-signal")
				b.seedView(cmd, 50, "granted", 0, 8)
				b.start()
				var c *call
				if trigger == "cursor" {
					c = b.next(events)
				} else {
					c = b.poll(50)
				}
				// A different writer completed recovery while this request remained live.
				exec(t, b.peer, "UPDATE hostres_cursor SET history_gen=1,seq=12 WHERE host_id=?", host)
				b.seedView(cmd, 50, "granted", 1, 3)
				switch trigger {
				case "cursor":
					c.json(t, 410, "error", object{"code": "cursor_unknown", "message": "old cursor"})
				case "missing":
					c.unknown(t)
				case "lower-revision":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 1))
				}
				b.pump()
				equal(t, b.cursor(), "1/0/12")
				equal(t, b.projection(cmd), "granted/3")
				equal(t, b.state(cmd), "starting/-")
			})
		})
	}
}

func TestRetiringSecretDuringUnfinishedRescan(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("stale-terminal-only")
		b.seedView(cmd, 50, "expired", 0, 8)
		exec(t, b.peer, "UPDATE stage_runs SET state='failed',ended_at=?,failure_class='lease_lost' WHERE id=?", stamp, *cmd.StageRunID)
		exec(t, b.peer, "UPDATE hostres_cursor SET history_gen=1,rescan_needed=1,seq=0")
		s := b.sessions(t)
		s.Current = session{fresh, nextSecret}
		s.Retiring = []session{{old, secret}}
		must(t, writeSessions(b, s))
		b.guardBaseline = true
		b.trapStatus = true
		b.start()
		b.next("/v1/status")
		equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		// Crash while the terminal-only status check is outstanding.
		b.stop()
		equal(t, b.cursor(), "1/1/0")
		b.start()
		status := b.next("/v1/status")
		equal(t, b.cursor(), "1/1/0")
		equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		status.json(t, 200, "status", b.status)
		b.next(events)
		equal(t, b.cursor(), "1/0/0")
		b.waitFor("unreferenced secret retirement", func() bool { return !slices.Contains(b.sessions(t).Retiring, session{old, secret}) })
		equal(t, b.projection(cmd), "expired/8")
	})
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
		b.waitFor("unknown reason", func() bool { return b.projection(cmd) == "draining/3" })
		equal(t, value[string](t, b.peer, "SELECT json_extract(lease_json,'$.end_reason') FROM stage_runs WHERE id=?", *cmd.StageRunID), "unknown")
		equal(t, value[string](t, b.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "stopping/lease_lost")
	})
}

func TestGenerationChangesAtWriterReservation(t *testing.T) {
	for _, input := range []string{"lease-view", "warning-event"} {
		t.Run(input, func(t *testing.T) {
			// SQLite authorizes deferred reads and writer reservations as BEGIN. Move
			// the reset one transaction later on each fresh run until the input commits.
			for target := int32(1); ; target++ {
				var fired atomic.Bool
				ok := t.Run(fmt.Sprintf("begin_%d", target), func(t *testing.T) {
					scenario(t, func(t *testing.T, b *lab) {
						b.establish()
						cmd := b.prepare("writer-fence")
						b.seedView(cmd, 50, "granted", 0, 2)
						exec(t, b.peer, "UPDATE hostres_cursor SET seq=2 WHERE host_id=?", host)
						b.start()
						stream, poll := b.next(events), b.poll(50)
						b.resetBeforeBegin(target, cmd, &fired)
						if input == "lease-view" {
							poll.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 77))
						} else {
							stream.stream(t, warning(3))
						}
						b.waitFor("competing reset or committed input", func() bool {
							return fired.Load() || b.projection(cmd) == "expired/77" || b.cursor() == "0/0/3"
						})
						if !fired.Load() {
							if target == 1 {
								t.Fatal("input bypassed writer reservation")
							}
							if input == "lease-view" {
								equal(t, b.projection(cmd), "expired/77")
							} else {
								equal(t, b.cursor(), "0/0/3")
								equal(t, b.imports(), 1)
								equal(t, b.notifications(), 1)
							}
							return
						}
						equal(t, b.cursor(), "1/0/0")
						equal(t, b.projection(cmd), "granted/2")
						equal(t, b.state(cmd), "starting/-")
						equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 0)
						equal(t, b.imports(), 0)
						equal(t, b.notifications(), 0)
					})
				})
				if !ok || !fired.Load() {
					return
				}
			}
		})
	}
}

func (b *lab) resetBeforeBegin(target int32, cmd contract.CommandRecord, fired *atomic.Bool) {
	t := b.t
	t.Helper()
	conn, err := b.db.Conn(t.Context())
	must(t, err)
	var begins atomic.Int32
	must(t, conn.Raw(func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, op, _, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthTransaction && op == "BEGIN" && begins.Add(1) == target {
				// The peer sees only committed state. Stop injecting once either input landed.
				result, err := b.peer.ExecContext(t.Context(), `UPDATE hostres_cursor SET history_gen=1,seq=0 WHERE host_id=? AND seq=2
 AND EXISTS(SELECT 1 FROM stage_runs WHERE id=? AND lease_rev=2)`, host, *cmd.StageRunID)
				if err != nil {
					t.Errorf("competing reset: %v", err)
					return sqlite.AuthorizerOK
				}
				rows, err := result.RowsAffected()
				if err != nil {
					t.Errorf("reset rows: %v", err)
				}
				fired.Store(rows == 1)
			}
			return sqlite.AuthorizerOK
		})
	}))
	must(t, conn.Close())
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
		b.waitFor("observed lease loss", func() bool { return b.projection(cmd) == "draining/3" })
		equal(t, value[string](t, b.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "stopping/lease_lost")
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", *cmd.StageRunID), 1)
	})
}
