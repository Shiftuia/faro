package step7_test

import (
	"context"
	"encoding/json"
	"errors"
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
		pending := b.handle(cmd)
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		// A simulated lost reply leaves a durable reference across rotation and restart.
		post.answer <- reply{err: io.ErrUnexpectedEOF}
		b.pump()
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
		b.stop()
		select {
		case err := <-pending:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Logf("interrupted command returned %v", err)
			}
		default:
			t.Fatal("interrupted submit still running")
		}
		// A second daemon has no in-memory references or worker goroutine.
		b.start()
		found := b.next(lookup())
		b.checkLookup(found, cmd)
		found.json(t, 200, "lease", b.view(cmd, 50, old, "draining", 5))
		b.waitFor("linked lease loss", func() bool { return b.state(cmd) == "failed/lease_lost" })
		equal(t, len(b.grants), 0)
		equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		b.stop()
		b.start()
		poll := b.next(leasePath(50))
		equal(t, poll.req.Header.Get("Authorization"), "Bearer "+secret)
		poll.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 6))
		b.waitFor("terminal lease and secret retirement", func() bool {
			return b.projection(cmd) == "expired/6" && !slices.Contains(b.sessions(t).Retiring, session{old, secret})
		})
	})
}
func (b *lab) state(cmd contract.CommandRecord) string {
	return value[string](b.t, b.peer, "SELECT state||'/'||coalesce(failure_class,'-') FROM stage_runs WHERE id=?", *cmd.StageRunID)
}
func (b *lab) projection(cmd contract.CommandRecord) string {
	return value[string](b.t, b.peer, "SELECT coalesce(json_extract(lease_json,'$.state')||'/'||lease_rev,'-') FROM stage_runs WHERE id=?", *cmd.StageRunID)
}
func (b *lab) checkLookup(c *call, cmd contract.CommandRecord) {
	b.t.Helper()
	equal(b.t, c.req.Header.Get("Authorization"), "Bearer "+secret)
	equal(b.t, c.req.URL.Query().Get("request_id"), string(cmd.ID))
	equal(b.t, slices.Contains(b.sessions(b.t).Retiring, session{old, secret}), true)
}
func TestUnboundedSubmitReplay(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("ambiguous")
		done := b.handle(cmd)
		first := b.next(submit)
		b.checkSubmit(first, cmd, old, secret)
		first.answer <- reply{err: io.ErrUnexpectedEOF} // Broker committed L; its reply never arrived.
		for i := range 40 {
			c := b.next(submit)
			b.checkSubmit(c, cmd, old, secret)
			equal(t, c.body, first.body)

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
			}
			equal(t, b.state(cmd), "starting/-")
			equal(t, len(b.grants), 0)
		}
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKindHostresUnavailable)
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='hostres_unreachable' AND cleared_event_id IS NULL"), 1)
		c := b.next(submit)
		b.checkSubmit(c, cmd, old, secret)
		c.json(t, 200, "lease", b.view(cmd, 50, old, "queued", 1))
		b.pump()
		equal(t, len(b.grants), 0)
		poll := b.next(leasePath(50))
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKindHostresQueued)
		poll.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 2))
		b.finished(done)
		equal(t, b.service.WaitKind(*cmd.StageRunID), contract.WaitKind(""))
		equal(t, len(b.grants), 1)
		equal(t, b.grants[0], cmd.ID)
		equal(t, b.opens, 1)
	})
}

func (b *lab) rotateWithIntent(cmd contract.CommandRecord) {
	b.t.Helper()
	b.start()
	b.next(events)
	b.intent(cmd, old)
	b.stop()
	b.ended = true
	b.start()
}
func (b *lab) cancelTask(cmd contract.CommandRecord) contract.CommandRecord {
	b.t.Helper()
	_, err := b.engine.CancelTask(b.t.Context(), b.cfg.Clients[0].Actor, *cmd.TaskID, contract.CancelRequest{IdempotencyKey: "cancel", Reason: "operator request"})
	must(b.t, err)
	return b.claim(b.t, contract.CommandKindStopJob)
}
func TestEndedSessionLookup(t *testing.T) {
	for _, outcome := range []string{"grant-after-404", "terminal", "stop-after-404", "wrong-404", "stale-404"} {
		t.Run(outcome, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				cmd := b.prepare(outcome)
				if outcome == "stop-after-404" {
					b.cancelTask(cmd)
				}
				b.rotateWithIntent(cmd)
				c := b.next(lookup())
				b.checkLookup(c, cmd)
				c.recovering(t)
				c = b.next(lookup())
				b.checkLookup(c, cmd)
				equal(t, b.count(submit), 0)
				switch outcome {
				case "grant-after-404", "stale-404":
					if outcome == "stale-404" {
						// The lookup was issued in g. Commit a restored history while the reply is outstanding.
						exec(t, b.peer, "UPDATE hostres_cursor SET history_gen=history_gen+1,rescan_needed=1,seq=0 WHERE host_id=?", host)
						c.unknown(t)
						c = b.next(lookup())
						b.checkLookup(c, cmd)
						equal(t, b.count(submit), 0)
					}
					c.unknown(t)
					p := b.next(submit)
					b.checkSubmit(p, cmd, fresh, nextSecret)
					p.json(t, 201, "lease", b.view(cmd, 50, fresh, "granted", 1))
					b.waitFor("grant after absence", func() bool { return len(b.grants) == 1 })
					equal(t, b.count(submit), 1)
				case "terminal":
					c.json(t, 200, "lease", b.view(cmd, 50, old, "expired", 4))
					b.waitFor("terminal lookup result", func() bool { return b.state(cmd) == "failed/lease_lost" })
					equal(t, b.projection(cmd), "expired/4")
					b.checkStarted(cmd, id(50))
					equal(t, b.count(submit), 0)
					equal(t, len(b.grants), 0)
				case "stop-after-404":
					c.unknown(t)
					b.waitFor("prepared stop", func() bool { return b.state(cmd) == "stopped/-" })
					b.checkStarted(cmd, "")
					equal(t, b.count(submit), 0)
					equal(t, len(b.grants), 0)
					equal(t, value[int](t, b.peer, "SELECT hostres_request_id IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
				case "wrong-404":
					// The message deliberately says unknown_lease. Only the typed code counts.
					c.json(t, 404, "error", object{"code": "unknown_session", "message": "unknown_lease"})
					b.waitFor("contract error", func() bool { return b.state(cmd) == "failed/spawn_error" })
					equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='hostres_contract'"), 1)
					equal(t, b.count(submit), 0)
				}
			})
		})
	}
}
func (b *lab) checkStarted(c contract.CommandRecord, leaseID string) {
	b.t.Helper()
	equal(b.t, value[int](b.t, b.peer, `SELECT count(*) FROM events s JOIN events e ON e.stage_run_id=s.stage_run_id AND e.seq>s.seq
 WHERE s.stage_run_id=? AND s.kind='stage_run.started' AND e.kind='stage_run.ended'
 AND coalesce(json_extract(s.payload_json,'$.hostres_lease.lease_id'),'')=?`, *c.StageRunID, leaseID), 1)
}
func TestCancelDuringSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("stop-in-flight")
		b.handle(cmd)
		late := b.next(submit)
		b.checkSubmit(late, cmd, old, secret)
		stop := b.cancelTask(cmd)
		done := b.handle(stop)
		// Stop must be able to recover the accepted POST even while its first reply is missing.
		p := b.next(submit)
		b.checkSubmit(p, cmd, old, secret)
		equal(t, p.body, late.body)
		granted := b.view(cmd, 50, old, "granted", 2)
		p.json(t, 200, "lease", granted)
		release := b.next(leasePath(50) + "/release")
		equal(t, release.req.Header.Get("Authorization"), "Bearer "+secret)
		var req object
		must(t, json.Unmarshal([]byte(release.body), &req))
		equal(t, req["outcome"], any("abandoned"))
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM events WHERE kind='stage_run.started' AND stage_run_id=? AND json_extract(payload_json,'$.hostres_lease.lease_id')=?", *cmd.StageRunID, id(50)), 1)
		late.json(t, 201, "lease", granted)
		b.pump()
		equal(t, len(b.grants), 0)
		receipt := wireFile(t, "receipt")
		receipt["lease_id"], receipt["seq"], receipt["outcome"] = id(50), 47, "abandoned"
		release.json(t, 200, "release-receipt", receipt)
		b.finished(done)
		equal(t, b.state(cmd), "stopped/-")
		b.checkStarted(cmd, id(50))
		equal(t, len(b.grants), 0)
	})
}

func TestIntentCommitPrecedesSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("failed-intent")
		exec(t, b.peer, `CREATE TRIGGER refuse_intent BEFORE UPDATE OF hostres_request_id ON stage_runs
 WHEN NEW.hostres_request_id IS NOT NULL BEGIN SELECT RAISE(ABORT,'intent write failed'); END`)
		done := b.handle(cmd)
		b.pump()
		equal(t, b.count(submit), 0)
		equal(t, len(b.grants), 0)
		equal(t, value[int](t, b.peer, "SELECT hostres_request_id IS NULL AND hostres_session_id IS NULL FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
		if _, err := os.Stat(runDir(cmd) + "/lease.json"); !os.IsNotExist(err) {
			t.Fatalf("manifest after failed intent: %v", err)
		}
		// Both returning the write error and retrying the same command are safe.
		exec(t, b.peer, "DROP TRIGGER refuse_intent")
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("reported success after lost intent")
			}
			done = b.handle(cmd)
		default:
		}
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		post.json(t, 201, "lease", b.view(cmd, 50, old, "granted", 2))
		b.finished(done)
		equal(t, len(b.grants), 1)
	})
}

func TestRotationDuringOutstandingSubmit(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.ttl = 12
		b.start()
		b.next(events)
		cmd := b.prepare("held-submit")
		b.handle(cmd)
		late := b.next(submit)
		b.checkSubmit(late, cmd, old, secret)
		// Another recovery has already stored the terminal view. Only an active
		// submit can now keep this session while the heartbeat replaces its file entry.
		b.seedView(cmd, 50, "expired", 0, 7)
		exec(t, b.peer, "UPDATE stage_runs SET state='failed',ended_at=?,failure_class='lease_lost' WHERE id=?", stamp, *cmd.StageRunID)
		b.ended = true
		b.waitFor("rotation", func() bool { return b.opens == 2 && b.sessions(t).Current.ID == fresh })
		if late.req.Context().Err() == nil {
			equal(t, slices.Contains(b.sessions(t).Retiring, session{old, secret}), true)
		}
		late.json(t, 200, "lease", b.view(cmd, 50, old, "granted", 2))
		b.pump()
		equal(t, len(b.grants), 0)
		equal(t, b.projection(cmd), "expired/7")
		equal(t, b.sessions(t).Current, session{fresh, nextSecret})
	})
}
