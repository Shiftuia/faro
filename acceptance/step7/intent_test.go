package step7_test

import (
	"context"
	"encoding/json"
	leases "github.com/Shiftuia/faro/adapters/hostres"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func TestSessionsResumeAndRetire(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		// A broker can negotiate a shorter TTL. Opening and resuming use the same file.
		b.ttl = 90
		b.start()
		b.next(events)
		equal(t, b.sessions(t).Current, session{old, secret})
		opens := b.count("/v1/sessions")
		beat := "/v1/sessions/" + old + "/heartbeat"
		base := b.count(beat)
		time.Sleep(30*time.Second - time.Nanosecond)
		b.pump()
		equal(t, b.count(beat), base)
		time.Sleep(time.Nanosecond)
		b.pump()
		equal(t, b.count(beat), base+1)
		b.stop()
		b.start()
		b.next(events)
		equal(t, b.count("/v1/sessions"), opens)
		equal(t, b.count(beat), base+2)
		cmd := b.prepare("rotate")
		b.handle(cmd)
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		// Hold the reply across rotation, then lose it while the original Handle is live.
		fd, err := os.Open(string(b.cfg.Hostres.SessionsFile))
		must(t, err)
		defer func() { must(t, fd.Close()) }()
		b.ended = true
		b.waitFor("session rotation", func() bool { return b.opens == 2 && b.sessions(t).Current.ID == fresh })
		s := b.sessions(t)
		equal(t, s.Current, session{fresh, nextSecret})
		equal(t, slices.Contains(s.Retiring, session{old, secret}), true)
		contents, err := io.ReadAll(fd)
		must(t, err)
		var previous sessions
		must(t, json.Unmarshal(contents, &previous))
		equal(t, previous.Current, session{old, secret})
		post.answer <- reply{err: io.ErrUnexpectedEOF}
		live := b.next(lookup())
		b.checkLookup(live, cmd)
		equal(t, b.submitsWith(nextSecret), 0)
		b.stop()
		done := b.redispatch(cmd)
		found := b.next(lookup())
		b.checkLookup(found, cmd)
		found.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 5))
		b.finished(done, "terminal")
		equal(t, b.projection(cmd), "lost/5")
		equal(t, b.submitsWith(nextSecret), 0)
		b.noLifecycle(cmd)
		// The worker has since confirmed unit inactivity. The draining lease still pins S.
		exec(t, b.peer, "UPDATE stage_runs SET state='failed',ended_at=?,failure_class='capacity_lost' WHERE id=?", stamp, *cmd.StageRunID)
		equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		b.stop()
		b.start()
		poll := b.next(leasePath(50))
		equal(t, poll.req.Header.Get("Authorization"), "Bearer "+secret)
		poll.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 6))
		b.waitFor("terminal lease and secret retirement", func() bool {
			return b.projection(cmd) == "lost/6" && !slices.Contains(b.sessions(t).Retiring, session{old, secret})
		})
	})
}
func (b *lab) state(cmd contract.CommandRecord) string {
	return b.fixture.state(b.t, cmd)
}
func (f *fixture) state(t *testing.T, cmd contract.CommandRecord) string {
	return value[string](t, f.peer, "SELECT state||'/'||coalesce(failure_class,'-') FROM stage_runs WHERE id=?", *cmd.StageRunID)
}
func (b *lab) projection(cmd contract.CommandRecord) string {
	return value[string](b.t, b.peer, "SELECT coalesce(broker_status||'/'||broker_version,'-') FROM stage_runs WHERE id=?", *cmd.StageRunID)
}
func (b *lab) noLifecycle(cmd contract.CommandRecord) {
	b.t.Helper()
	equal(b.t, value[int](b.t, b.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind IN ('stage_run.started','stage_run.ended')", *cmd.StageRunID), 0)
	equal(b.t, value[int](b.t, b.peer, "SELECT ended_at IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
}
func (b *lab) submitsWith(key string) int {
	n := 0
	for _, c := range b.calls {
		if c.req.URL.Path == submit && c.req.Header.Get("Authorization") == "Bearer "+key {
			n++
		}
	}
	return n
}
func (b *lab) unresolved(done <-chan handled) {
	b.t.Helper()
	b.pump()
	select {
	case r := <-done:
		b.t.Fatalf("command resolved early: %+v", r)
	default:
	}
}
func (b *lab) checkLookup(c *call, cmd contract.CommandRecord) {
	b.t.Helper()
	equal(b.t, c.req.Header.Get("Authorization"), "Bearer "+secret)
	equal(b.t, c.req.URL.Query().Get("request_id"), string(cmd.ID))
	equal(b.t, slices.Contains(b.sessions(b.t).Retiring, session{old, secret}), true)
}

// INV-16, INV-19
func TestUnboundedSubmitReplay(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.useCgroups()
		b.start()
		b.next(events)
		cmd := b.prepare("ambiguous")
		done := b.handleWithSlice(cmd, grantedSlice)
		first := b.next(submit)
		b.checkSubmit(first, cmd, old, secret)
		outage := time.Now()
		first.answer <- reply{err: io.ErrUnexpectedEOF} // Broker committed L; its reply never arrived.
		b.pump()
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_unreachable'"), 0)
		for i := range 40 {
			c := b.next(submit)
			b.checkSubmit(c, cmd, old, secret)

			if i%2 == 0 {
				c.recovering(t)
			} else {
				c.answer <- reply{err: context.DeadlineExceeded}
			}
			// Advance well past the session TTL and the configured alert threshold.
			// Heartbeats continue to succeed while the submit endpoint is unavailable.
			b.pump()
			for range 30 {
				time.Sleep(time.Second)
				b.pump()
				if time.Since(outage) < time.Duration(b.cfg.Hostres.AlertAfterS)*time.Second {
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_unreachable'"), 0)
				}
			}
			equal(t, b.state(cmd), "starting/-")
			b.unresolved(done)
		}
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKindBrokerUnavailable)
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_unreachable' AND cleared_event_id IS NULL"), 1)
		c := b.next(submit)
		b.checkSubmit(c, cmd, old, secret)
		c.json(t, 200, "lease", b.view(cmd, 50, old, "queued", 1))
		b.pump()
		b.unresolved(done)
		poll := b.next(leasePath(50))
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKindBrokerWaiting)
		poll.json(t, 200, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
		b.finished(done, "granted")
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKind(""))
		b.waitFor("outage alert cleared", func() bool {
			return value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_unreachable' AND cleared_event_id IS NULL") == 0
		})
		equal(t, b.opens, 1)
	})
}

func (b *lab) rotateWithIntent(cmd, claimed contract.CommandRecord) <-chan handled {
	b.t.Helper()
	b.start()
	b.next(events)
	b.intent(cmd, old)
	b.stop()
	b.ended = true
	return b.redispatch(claimed)
}
func (b *lab) cancelTask(cmd contract.CommandRecord) contract.CommandRecord {
	b.t.Helper()
	return b.fixture.cancel(b.t, cmd)
}
func (f *fixture) cancel(t *testing.T, cmd contract.CommandRecord) contract.CommandRecord {
	t.Helper()
	_, err := f.engine.CancelTask(t.Context(), f.cfg.Clients[0].Actor, *cmd.TaskID, contract.CancelRequest{IdempotencyKey: contract.IdempotencyKey("cancel-" + string(cmd.ID)), Reason: "operator request"})
	must(t, err)
	return f.claim(t, contract.CommandKindStopJob)
}

// INV-19
func TestEndedSessionLookup(t *testing.T) {
	for _, outcome := range []string{"grant-after-404", "terminal", "stop-after-404", "wrong-404", "stale-404", "cancel-at-404"} {
		t.Run(outcome, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				cmd := b.prepare(outcome)
				claimed := cmd
				if outcome == "stop-after-404" {
					claimed = b.cancelTask(cmd)
				}
				done := b.rotateWithIntent(cmd, claimed)
				c := b.next(lookup())
				b.checkLookup(c, cmd)
				c.recovering(t)
				c = b.next(lookup())
				b.checkLookup(c, cmd)
				equal(t, b.submitsWith(nextSecret), 0)
				switch outcome {
				case "grant-after-404", "stale-404":
					if outcome == "stale-404" {
						// The lookup was issued in g. Commit a restored history while the reply is outstanding.
						exec(t, b.peer, "UPDATE broker_cursor SET history_gen=history_gen+1,seq=0 WHERE host_id=?", host)
						c.unknown(t)
						c = b.next(lookup())
						b.checkLookup(c, cmd)
						equal(t, b.submitsWith(nextSecret), 0)
					}
					c.unknown(t)
					p := b.next(submit)
					b.checkSubmit(p, cmd, fresh, nextSecret)
					p.json(t, 201, "lease", b.view(cmd, 50, fresh, "granted", 1))
					b.finished(done, "granted")
					equal(t, b.submitsWith(nextSecret), 1)
				case "terminal":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 4))
					b.finished(done, "terminal")
					equal(t, b.projection(cmd), "lost/4")
					equal(t, b.submitsWith(nextSecret), 0)
				case "cancel-at-404":
					b.cancelTask(cmd)
					c.unknown(t)
					b.noHandoff(done)
					equal(t, value[int](t, b.peer, "SELECT coalesce(json_extract(broker_ref,'$.session_id'),'') <> ? FROM stage_runs WHERE id=?", fresh, *cmd.StageRunID), 1)
					equal(t, b.submitsWith(nextSecret), 0)
				case "stop-after-404":
					c.unknown(t)
					b.finished(done, "absent")
					equal(t, b.submitsWith(nextSecret), 0)
					equal(t, value[int](t, b.peer, "SELECT json_extract(broker_ref,'$.request_id') IS NULL AND json_extract(broker_ref,'$.session_id') IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
				case "wrong-404":
					// The message deliberately says unknown_lease. Only the typed code counts.
					c.json(t, 404, "error", object{"code": "unknown_session", "message": "unknown_lease"})
					b.finished(done, "rejected")
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_contract'"), 1)
					equal(t, b.submitsWith(nextSecret), 0)
				}
				b.noLifecycle(cmd)
			})
		})
	}
}
func TestCancelDuringSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("stop-in-flight")
		start := b.handle(cmd)
		late := b.next(submit)
		b.checkSubmit(late, cmd, old, secret)
		stop := b.cancelTask(cmd)
		done := b.handle(stop)
		// Stop must be able to recover the accepted POST even while its first reply is missing.
		p := b.next(submit)
		b.checkSubmit(p, cmd, old, secret)
		granted := b.view(cmd, 50, old, "granted", 2)
		p.json(t, 200, "lease", granted)
		release := b.next(leasePath(50) + "/release")
		equal(t, release.req.Header.Get("Authorization"), "Bearer "+secret)
		equal(t, value[string](t, b.peer, "SELECT json_extract(broker_ref,'$.lease_id') FROM stage_runs WHERE id=?", *cmd.StageRunID), id(50))
		var req object
		must(t, json.Unmarshal([]byte(release.body), &req))
		equal(t, req["outcome"], any("abandoned"))
		release.recovering(t)
		b.unresolved(done)
		release = b.next(leasePath(50) + "/release")
		equal(t, release.req.Header.Get("Authorization"), "Bearer "+secret)
		must(t, json.Unmarshal([]byte(release.body), &req))
		equal(t, req["outcome"], any("abandoned"))
		b.unresolved(done)
		late.json(t, 201, "lease", granted)
		b.pump()
		receipt := wireFile(t, "receipt")
		receipt["lease_id"], receipt["seq"], receipt["outcome"] = id(50), 47, "abandoned"
		release.json(t, 200, "release-receipt", receipt)
		b.finished(done, "released")
		must(t, b.manifestAtHandoff(t.Context(), cmd, "granted", ""))
		b.noHandoff(start)
		b.noLifecycle(cmd)
	})
}

// INV-16, INV-19
func TestIntentCommitPrecedesSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("failed-intent")
		exec(t, b.peer, `CREATE TRIGGER refuse_intent BEFORE UPDATE OF broker_ref ON stage_runs
 WHEN json_extract(NEW.broker_ref,'$.request_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'intent write failed'); END`)
		done := b.handle(cmd)
		b.pump()
		equal(t, b.count(submit), 0)
		equal(t, value[int](t, b.peer, "SELECT json_extract(broker_ref,'$.request_id') IS NULL AND json_extract(broker_ref,'$.session_id') IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
		if _, err := os.Stat(runDir(cmd) + "/lease.json"); !os.IsNotExist(err) {
			t.Fatalf("manifest after failed intent: %v", err)
		}
		// Both returning the write error and retrying the same command are safe.
		exec(t, b.peer, "DROP TRIGGER refuse_intent")
		select {
		case r := <-done:
			if r.err == nil {
				t.Fatal("reported success after lost intent")
			}
			done = b.handle(cmd)
		default:
		}
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		post.json(t, 201, "lease", b.view(cmd, 50, old, "granted", 2))
		b.finished(done, "granted")
	})
}

func TestRotationDuringOutstandingSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.useCgroups()
		b.ttl = 12
		b.start()
		b.next(events)
		cmd := b.prepare("held-submit")
		done := b.handle(cmd)
		late := b.next(submit)
		b.checkSubmit(late, cmd, old, secret)
		// Another recovery has already stored the terminal view. Only an active
		// submit can now keep this session while the heartbeat replaces its file entry.
		b.seedView(cmd, 50, "expired", 0, 7)
		ref := leases.LeaseRef{SessionID: contract.UUID(old), RequestID: string(cmd.ID), LeaseID: contract.UUID(id(50)), Seq: 47}
		writeLeaseRef(t, cmd, ref)
		before := string(read(t, runDir(cmd)+"/lease.json"))
		exec(t, b.peer, "UPDATE stage_runs SET state='failed',ended_at=?,failure_class='capacity_lost' WHERE id=?", stamp, *cmd.StageRunID)
		b.ended = true
		b.waitFor("rotation", func() bool { return b.opens == 2 && b.sessions(t).Current.ID == fresh })
		must(t, late.req.Context().Err())
		equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		late.json(t, 200, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
		b.pump()
		equal(t, b.projection(cmd), "lost/7")
		equal(t, b.sessions(t).Current, session{fresh, nextSecret})
		equal(t, string(read(t, runDir(cmd)+"/lease.json")), before)
		b.waitFor("retirement after submit completes", func() bool { return !slices.Contains(b.sessions(t).Retiring, session{old, secret}) })
		b.noHandoff(done)
	})
}

func (b *lab) noHandoff(done <-chan handled) {
	b.t.Helper()
	b.waitFor("interrupted start", func() bool {
		select {
		case result := <-done:
			if result.outcome == "granted" {
				b.t.Fatal("interrupted start returned a grant")
			}
			return true
		default:
			return false
		}
	})
}

func TestCancelWithoutStopHandler(t *testing.T) {
	for _, when := range []string{"before-handle", "before-grant"} {
		t.Run(when, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.start()
				b.next(events)
				cmd := b.prepare(when)
				if when == "before-handle" {
					b.cancelTask(cmd)
					b.noHandoff(b.handle(cmd))
					equal(t, b.count(submit), 0)
				} else {
					done := b.handle(cmd)
					post := b.next(submit)
					b.checkSubmit(post, cmd, old, secret)
					b.cancelTask(cmd)
					post.json(t, 201, "lease", b.view(cmd, 50, old, "granted", 1))
					b.noHandoff(done)
					equal(t, b.count(submit), 1)
				}
				b.noLifecycle(cmd)
			})
		})
	}
}

func TestSubmitOutcomes(t *testing.T) {
	for _, why := range []string{"session-ended", "conflict", "restart-current"} {
		t.Run(why, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.start()
				b.next(events)
				cmd := b.prepare(why)
				done := b.handle(cmd)
				post := b.next(submit)
				b.checkSubmit(post, cmd, old, secret)
				switch why {
				case "session-ended":
					// Only submit has seen the tombstone. The heartbeat has not triggered rotation.
					b.holdHeartbeat = true
					post.json(t, 410, "error", object{"code": "session_ended", "message": "expired", "session_end_reason": "ttl_elapsed"})
					b.pump()
					found := b.next(lookup())
					equal(t, found.req.Header.Get("Authorization"), "Bearer "+secret)
					equal(t, found.req.URL.Query().Get("request_id"), string(cmd.ID))
					equal(t, b.submitsWith(nextSecret), 0)
					found.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 3))
					b.finished(done, "terminal")
					equal(t, b.projection(cmd), "lost/3")
				case "conflict":
					post.json(t, 409, "error", object{"code": "idempotency_conflict", "message": "temporary outage"})
					b.finished(done, "rejected")
					equal(t, b.count(submit), 1)
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_contract'"), 1)
					b.hasRejectionEvidence(cmd)
				case "restart-current":
					// Broker accepted K but the process died before it received the reply.
					b.stop()
					done = b.redispatch(cmd)
					replay := b.next(submit)
					b.checkSubmit(replay, cmd, old, secret)
					replay.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 2))
					b.finished(done, "granted")
					equal(t, b.opens, 1)
				}
				b.noLifecycle(cmd)
			})
		})
	}
}

func TestTransientHeartbeat(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.ttl = 12
		b.start()
		b.next(events)
		b.holdHeartbeat = true
		path := "/v1/sessions/" + old + "/heartbeat"
		b.next(path).recovering(t)
		retry := b.next(path)
		equal(t, b.opens, 1)
		equal(t, b.sessions(t).Current, session{old, secret})
		b.holdHeartbeat = false
		retry.json(t, 410, "error", object{"code": "session_ended", "message": "expired", "session_end_reason": "ttl_elapsed"})
		b.waitFor("heartbeat on replacement session", func() bool { return b.count("/v1/sessions/"+fresh+"/heartbeat") > 0 })
		equal(t, b.sessions(t).Current, session{fresh, nextSecret})
	})
}

func TestCorruptSessionsFile(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		path := string(b.cfg.Hostres.SessionsFile)
		const truncated = `{"current":{"session_id":"`
		must(t, os.WriteFile(path, []byte(truncated), 0600))
		b.start()
		b.pump()
		select {
		case err := <-b.done:
			if err == nil {
				t.Fatal("startup reported success with corrupt sessions file")
			}
		default:
			time.Sleep(time.Duration(b.ttl) * time.Second)
			b.pump()
		}
		equal(t, b.opens, 0)
		equal(t, string(read(t, path)), truncated)
	})
}
