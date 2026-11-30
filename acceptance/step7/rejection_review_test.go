package step7_test

import (
	"context"
	leases "github.com/Shiftuia/faro/adapters/hostres"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func writeLeaseRef(t *testing.T, cmd contract.CommandRecord, ref leases.LeaseRef) {
	t.Helper()
	must(t, os.WriteFile(runDir(cmd)+"/lease.json", []byte(encode(t, ref)), 0600))
}

func (b *lab) hasRejectionEvidence(cmd contract.CommandRecord) {
	b.t.Helper()
	equal(b.t, b.rejectionEvidence(cmd), 1)
}

func (b *lab) rejectionEvidence(cmd contract.CommandRecord) int {
	b.t.Helper()
	return value[int](b.t, b.peer, `SELECT
        coalesce(json_extract(broker_ref,'$.session_id')=? AND json_extract(broker_ref,'$.request_id')=?,0)
        OR coalesce(broker_status='lost' AND broker_reason='denied',0)
      FROM stage_runs WHERE id=?`, old, cmd.ID, *cmd.StageRunID)
}

func TestSubmitRejectionSurvivesCrashBeforeAlert(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		cmd := b.prepare("crash-at-rejection")
		raising := make(chan struct{}, 1)
		b.startWithState(alertBoundary{State: leases.StateFor(b.engine), beforeRaise: func(ctx context.Context, kind contract.AlertKind, subject string) error {
			if kind == contract.AlertKindBrokerContract && subject == string(*cmd.StageRunID) {
				select {
				case raising <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}})
		b.next(events)
		done := b.handle(cmd)
		post := b.next(submit)
		b.checkSubmit(post, cmd, old, secret)
		post.json(t, http.StatusUnprocessableEntity, "error", object{
			"code": "lease_rejected", "message": "request exceeds capacity",
			"lease_id": id(50), "lease_state": "rejected", "end_reason": "infeasible",
		})

		// The manager may read the rejected view before it raises the alert.
		b.waitFor("rejection at alert write", func() bool {
			for _, c := range b.calls {
				if c.taken || c.req.Context().Err() != nil {
					continue
				}
				if c.req.URL.Path == lookup() || c.req.URL.Path == leasePath(50) {
					equal(t, c.req.Header.Get("Authorization"), "Bearer "+secret)
					v := b.view(cmd, 50, old, "expired", 2)
					delete(v, "granted_at")
					delete(v, "usage")
					v["state"], v["end_reason"] = "rejected", "infeasible"
					c.taken = true
					c.json(t, http.StatusOK, "lease", v)
				}
			}
			select {
			case <-raising:
				return true
			default:
				return false
			}
		})
		b.unresolved(done)
		b.noLifecycle(cmd)
		equal(t, b.activeAlert(contract.AlertKindBrokerContract, cmd), 0)
		if b.rejectionEvidence(cmd) != 1 {
			t.Error("rejection evidence was lost before the alert and run outcome committed")
		}

		b.stop()
		b.ended = true
		if b.projection(cmd) == "-" {
			restarted := b.redispatch(cmd)
			first := b.nextWhere("old-session lookup before any replay", func(c *call) bool {
				return c.req.URL.Path == lookup() || c.req.URL.Path == submit
			})
			if first.req.URL.Path == submit {
				t.Fatal("replayed the rejected request after rotation without looking it up in the original session")
			}
			b.checkLookup(first, cmd) // Leave the old-session reply outstanding.
			b.unresolved(restarted)
		} else {
			// A rejected projection can also move the run to stopping, so
			// startup may have no eligible start attempt left to reclaim.
			must(t, b.engine.Startup(t.Context()))
			b.start()
			b.next(events)
		}
		b.pump()
		b.hasRejectionEvidence(cmd)
		equal(t, b.submitsWith(nextSecret), 0)
		b.noLifecycle(cmd)
	})
}

// INV-20
func TestMalformedSubmitErrorDoesNotSettleIntent(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"truncated-json", `{"code":`},
		{"missing-required-fields", `{"code":"lease_rejected"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.start()
				b.next(events)
				cmd := b.prepare("malformed-refusal")
				done := b.handle(cmd)
				first := b.next(submit)
				b.checkSubmit(first, cmd, old, secret)
				first.answer <- reply{code: http.StatusUnprocessableEntity, kind: "application/json", body: tc.body}
				b.unresolved(done)
				retry := b.next(submit)
				b.checkSubmit(retry, cmd, old, secret)
				equal(t, b.activeAlert(contract.AlertKindBrokerContract, cmd), 0)
				retry.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "granted", 1))
				b.finished(done, "granted")
			})
		})
	}
}

// INV-20
func TestEndedLookupRequiresDecoded404(t *testing.T) {
	for _, defect := range []string{"wrong-status", "malformed-body"} {
		t.Run(defect, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				cmd := b.prepare("unconfirmed-absence")
				done := b.rotateWithIntent(cmd, cmd)
				first := b.next(lookup())
				b.checkLookup(first, cmd)
				if defect == "wrong-status" {
					first.json(t, http.StatusServiceUnavailable, "error", object{"code": "unknown_lease", "message": "unconfirmed"})
				} else {
					first.answer <- reply{code: http.StatusNotFound, kind: "application/json", body: `{"code":"unknown_lease"}`}
				}
				b.unresolved(done)
				equal(t, b.submitsWith(nextSecret), 0)
				confirmed := b.next(lookup())
				b.checkLookup(confirmed, cmd)
				equal(t, b.submitsWith(nextSecret), 0)
				confirmed.unknown(t)
				post := b.next(submit)
				b.checkSubmit(post, cmd, fresh, nextSecret)
				post.json(t, http.StatusCreated, "lease", b.view(cmd, 50, fresh, "granted", 1))
				b.finished(done, "granted")
			})
		})
	}
}

// INV-20
func TestSubmitTombstoneRequiresStatus410(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.start()
		b.next(events)
		cmd := b.prepare("unconfirmed-tombstone")
		done := b.handle(cmd)
		post := b.next(submit)
		post.json(t, http.StatusServiceUnavailable, "error", object{
			"code": "session_ended", "message": "unconfirmed", "session_end_reason": "ttl_elapsed",
		})
		b.unresolved(done)
		equal(t, b.count(lookup()), 0)
		equal(t, b.opens, 1)
		retry := b.next(submit)
		b.checkSubmit(retry, cmd, old, secret)
		retry.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "granted", 1))
		b.finished(done, "granted")
	})
}

func TestReleaseTombstoneRequiresDecoded410(t *testing.T) {
	for _, defect := range []string{"wrong-status", "malformed-body"} {
		t.Run(defect, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.establish()
				cmd := b.prepare("unconfirmed-release-tombstone")
				b.seedView(cmd, 50, "granted", 0, 2)
				stop := b.cancelTask(cmd)
				b.start()
				b.next(events)
				done := b.handle(stop)
				path := leasePath(50) + "/release"
				first := b.next(path)
				if defect == "wrong-status" {
					first.json(t, http.StatusServiceUnavailable, "error", object{
						"code": "lease_expired", "message": "unconfirmed",
						"lease_id": id(50), "lease_state": "expired", "end_reason": "session_expired",
					})
				} else {
					first.answer <- reply{code: http.StatusGone, kind: "application/json", body: `{"code":"lease_expired"}`}
				}
				b.unresolved(done)
				b.confirmRelease(b.next(path), 50, secret)
				b.finished(done, "released")
				equal(t, b.cursor(), "0/0")
			})
		})
	}
}

func TestQueuedWatcherOutageAndRecovery(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.useCgroups()
		b.cfg.Hostres.AlertAfterS = 12
		b.start()
		b.next(events)
		cmd := b.prepare("queued-watcher-outage")
		done := b.handleWithSlice(cmd, grantedSlice)
		b.next(submit).json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "queued", 1))
		wait := func() contract.WaitKind { return b.service.WaitKind(*cmd.StageRunID) }
		b.waitFor("queued wait", func() bool { return wait() == contract.WaitKindBrokerWaiting })
		poll := b.poll(50)
		failedAt := time.Now()
		poll.recovering(t)
		b.pump()
		// Drive failed GETs at the broker boundary until the configured
		// threshold. Heartbeats remain healthy throughout.
		for time.Since(failedAt) < 2*time.Duration(b.cfg.Hostres.AlertAfterS)*time.Second {
			if time.Since(failedAt) < time.Duration(b.cfg.Hostres.AlertAfterS)*time.Second {
				equal(t, b.activeAlert(contract.AlertKindBrokerUnreachable, cmd), 0)
			}
			poll = b.poll(50)
			poll.recovering(t)
			b.unresolved(done)
		}
		equal(t, wait(), contract.WaitKindBrokerUnavailable)
		equal(t, b.activeAlert(contract.AlertKindBrokerUnreachable, cmd), 1)
		equal(t, b.projection(cmd), "waiting/1")
		equal(t, b.state(cmd), "starting/-")
		equal(t, b.count(submit), 1)

		// A successful watcher read clears the outage while the lease is
		// still queued. Use the same revision to model a long-poll timeout.
		b.poll(50).json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "queued", 1))
		b.waitFor("queued wait and cleared outage", func() bool {
			return wait() == contract.WaitKindBrokerWaiting && b.activeAlert(contract.AlertKindBrokerUnreachable, cmd) == 0
		})
		b.unresolved(done)
		b.poll(50).json(t, http.StatusOK, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
		b.finished(done, "granted")
		equal(t, wait(), contract.WaitKind(""))
	})
}
