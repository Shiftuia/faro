package step7_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/leases"
)

const grantedSlice = "res-faro-L0193a1b2000070008000000000000032.slice"

func (b *lab) useCgroups() {
	b.health["mode"], b.status["mode"] = "cgroup", "cgroup"
}

func (b *lab) cgroupGrant(cmd contract.CommandRecord, rev int, slice string) object {
	v := b.view(cmd, 50, old, "granted", rev)
	g := v["grant"].(object)
	mem := v["request"].(object)["mem_mib"]
	g["mode"], g["slice"], g["cpu_weight"] = "cgroup", slice, 100
	g["mem_high_mib"], g["mem_max_mib"] = mem, mem
	g["env"].(object)["HOSTRES_SLICE"] = slice
	return v
}

func TestLateSubmitCannotOverwriteRestoredGrant(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.useCgroups()
		b.start()
		b.next(events)
		cmd := b.prepare("submit-across-reset")
		done := b.handleWithSlice(cmd, grantedSlice)
		late := b.next(submit)
		b.checkSubmit(late, cmd, old, secret)

		// The reset commits while the old POST is outstanding. The baseline
		// finds the same intent in the restored broker and accepts its grant.
		must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
		baseline := b.nextWhere("baseline reconciliation", func(c *call) bool {
			return c.req.URL.Path == submit || c.req.URL.Path == lookup()
		})
		baseline.json(t, http.StatusOK, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
		b.next(events)
		equal(t, b.cursor(), "1/0/0")
		equal(t, b.projection(cmd), "granted/2")

		// Keep the late response deliverable and give it a different slice.
		// A fresh read, if needed at handoff, always returns the accepted grant.
		must(t, late.req.Context().Err())
		late.json(t, http.StatusOK, "lease", b.cgroupGrant(cmd, 8, "res-stale-L0193a1b2000070008000000000000032.slice"))
		b.finishRestoredGrant(done, cmd)
		equal(t, b.projection(cmd), "granted/2")
	})
}

// Allow a fresh read of the grant if the manager needs one to rebuild lease.json.
func (b *lab) finishRestoredGrant(done <-chan handled, cmd contract.CommandRecord) {
	b.t.Helper()
	b.waitFor("current grant handoff", func() bool {
		for _, c := range b.calls {
			if c.req.URL.Path == leasePath(50) && !c.taken && c.req.Context().Err() == nil {
				c.taken = true
				c.json(b.t, http.StatusOK, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
			}
		}
		select {
		case r := <-done:
			must(b.t, r.err)
			equal(b.t, r.outcome, "granted")
			return true
		default:
			return false
		}
	})
}

func TestRecoveryFencesStoredGrant(t *testing.T) {
	for _, boundary := range []string{"first-heartbeat", "retiring-session", "pending-rescan", "old-history"} {
		t.Run(boundary, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.useCgroups()
				b.start()
				b.next(events)
				cmd := b.prepare("recover-" + boundary)
				original := b.handleWithSlice(cmd, grantedSlice)
				b.next(submit).json(t, http.StatusCreated, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
				b.finished(original, "granted")
				b.stop()

				switch boundary {
				case "first-heartbeat", "retiring-session":
					time.Sleep(301 * time.Second)
					b.ended = true
					b.holdHeartbeat = boundary == "first-heartbeat"
				case "pending-rescan":
					must(t, b.engine.ResetHostresHistory(t.Context(), host, 0))
				case "old-history":
					exec(t, b.peer, "UPDATE hostres_cursor SET history_gen=1 WHERE host_id=?", host)
				}
				must(t, b.engine.Startup(t.Context()))
				b.start()
				var baseline *call
				switch boundary {
				case "first-heartbeat":
					b.next("/v1/sessions/" + old + "/heartbeat")
				case "retiring-session":
					b.next(events)
					equal(t, b.sessions(t).Current.ID, fresh)
					// Hold the broker's answer about the old recorded lease.
					b.poll(50)
				case "pending-rescan":
					baseline = b.next(leasePath(50))
					equal(t, b.cursor(), "1/1/0")
				case "old-history":
					baseline = b.poll(50)
					equal(t, b.cursor(), "1/0/0")
				}
				claimed := b.claim(t, contract.CommandKindStartJob)
				equal(t, claimed.ID, cmd.ID)
				done := b.handleWithSlice(claimed, grantedSlice)
				b.pump()
				select {
				case r := <-done:
					if r.outcome == "granted" {
						t.Fatalf("recovery handed off the stored grant at %s: %+v", boundary, r)
					}
					if baseline != nil {
						t.Fatalf("recovery ended before reading the usable lease: %+v", r)
					}
				default:
				}
				if baseline != nil {
					baseline.json(t, http.StatusOK, "lease", b.cgroupGrant(cmd, 2, grantedSlice))
					b.finishRestoredGrant(done, cmd)
					equal(t, value[int](t, b.peer, "SELECT lease_gen FROM stage_runs WHERE id=?", *cmd.StageRunID), 1)
				}
				b.noLifecycle(cmd)
				equal(t, b.count(submit), 1)
			})
		})
	}
}

type alertBoundary struct {
	leases.State
	beforeClear func(context.Context, contract.AlertKind, string) error
	beforeRaise func(context.Context, contract.AlertKind, string) error
}

func (s alertBoundary) ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	if s.beforeClear != nil {
		if err := s.beforeClear(ctx, kind, subject); err != nil {
			return err
		}
	}
	return s.State.ClearAlert(ctx, kind, subject)
}

func (s alertBoundary) RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	if s.beforeRaise != nil {
		if err := s.beforeRaise(ctx, kind, subject); err != nil {
			return err
		}
	}
	return s.State.RaiseAlert(ctx, kind, subject)
}

func TestCancelWhileClearingHandoffAlert(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("cancel-during-alert-clear")
		b.seedView(cmd, 50, "granted", 0, 2)
		ref := contract.HostresLeaseRef{SessionID: contract.UUID(old), RequestID: string(cmd.ID), LeaseID: contract.UUID(id(50)), Seq: 47}
		writeLeaseRef(t, cmd, ref)
		must(t, b.engine.RaiseAlert(t.Context(), contract.AlertKindHostresUnreachable, string(*cmd.StageRunID)))

		clearing, proceed := make(chan struct{}, 1), make(chan struct{})
		b.startWithState(alertBoundary{State: b.engine, beforeClear: func(ctx context.Context, kind contract.AlertKind, subject string) error {
			if kind == contract.AlertKindHostresUnreachable && subject == string(*cmd.StageRunID) {
				select {
				case clearing <- struct{}{}:
				default:
				}
				select {
				case <-proceed:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}})
		b.next(events)
		done := b.handle(cmd)
		poll := b.poll(50)
		poll.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 3))
		b.waitFor("grant alert clearance", func() bool {
			select {
			case <-clearing:
				return true
			default:
				return false
			}
		})
		b.cancelTask(cmd) // Do not start the stop handler.
		close(proceed)
		b.noHandoff(done)
		equal(t, b.state(cmd), "stopping/-")
		equal(t, b.activeAlert(contract.AlertKindHostresUnreachable, cmd), 0)
		b.noLifecycle(cmd)
	})
}
