package step7_test

import (
	"context"
	"net/http"
	"testing"

	leases "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
)

type handoffContextKey struct{}

type handoffBoundary struct {
	leases.State
	cleared, read chan struct{}
	returnRead    <-chan struct{}
}

func (s handoffBoundary) ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error {
	err := s.State.ClearAlert(ctx, kind, subject)
	if err == nil && ctx.Value(handoffContextKey{}) == true && kind == contract.AlertKindBrokerUnreachable {
		select {
		case <-s.cleared:
		default:
			close(s.cleared)
		}
	}
	return err
}

func (s handoffBoundary) HostresRun(ctx context.Context, runID contract.UUID) (leases.Run, error) {
	run, err := s.State.HostresRun(ctx, runID)
	if err != nil || ctx.Value(handoffContextKey{}) != true || run.State != contract.StageRunStateStarting ||
		run.Lease == nil || run.Lease.State != "granted" {
		return run, err
	}
	select {
	case <-s.cleared:
		select {
		case <-s.read:
			return run, nil
		default:
			close(s.read)
		}
	case <-ctx.Done():
		return run, ctx.Err()
	default:
		return run, nil
	}
	select {
	case <-s.returnRead:
		return run, nil
	case <-ctx.Done():
		return run, ctx.Err()
	}
}

func TestCancelAfterHandoffReadsEligibility(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		cmd := b.prepare("cancel-after-eligibility-read")
		b.seedView(cmd, 50, "granted", 0, 2)
		returnRead := make(chan struct{})
		port := handoffBoundary{
			State:      leases.StateFor(b.engine),
			cleared:    make(chan struct{}),
			read:       make(chan struct{}),
			returnRead: returnRead,
		}
		b.startWithState(port)
		b.next(events)
		b.poll(50).json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "granted", 3))
		b.waitFor("live grant", func() bool { return b.projection(cmd) == "held/3" })
		ctx := context.WithValue(b.ctx, handoffContextKey{}, true)
		attempt := value[int64](t, b.peer, "SELECT attempts FROM outbox WHERE id=?", cmd.ID)
		done := make(chan handled, 1)
		go func() {
			outcome, err := b.service.Handle(ctx, cmd, attempt)
			done <- handled{outcome, err}
		}()
		b.waitFor("handoff eligibility read", func() bool {
			select {
			case <-port.read:
				return true
			default:
				return false
			}
		})

		cancellation := make(chan error, 1)
		go func() {
			_, err := b.engine.CancelTask(b.ctx, b.cfg.Clients[0].Actor, *cmd.TaskID,
				contract.CancelRequest{IdempotencyKey: "cancel-at-handoff", Reason: "operator request"})
			cancellation <- err
		}()
		b.pump()
		// Cancel may be waiting for the same owner. In that case the
		// handoff can finish first while the run still accepts a grant.
		cancelCommitted := b.state(cmd) == "stopping/-"
		close(returnRead)
		b.waitFor("handoff result", func() bool {
			select {
			case got := <-done:
				if got.outcome == leases.OutcomeGranted {
					must(t, got.err)
					if cancelCommitted {
						t.Fatal("handoff returned granted after cancellation committed")
					}
				}
				return true
			default:
				return false
			}
		})
		b.waitFor("cancellation", func() bool {
			select {
			case err := <-cancellation:
				must(t, err)
				return true
			default:
				return false
			}
		})
		equal(t, b.state(cmd), "stopping/-")
		equal(t, value[string](t, b.peer, "SELECT stop_cause FROM stage_runs WHERE id=?", *cmd.StageRunID), "cancel")
		b.noLifecycle(cmd) // The stop handler was never dispatched.
	})
}

func TestStaleOutageRaiseCannotReopenClearedAlert(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.establish()
		b.cfg.Hostres.AlertAfterS = 1
		cmd := b.prepare("late-outage-raise")
		b.seedView(cmd, 50, "queued", 0, 2)
		const kind = contract.AlertKindBrokerUnreachable
		raising, proceed := make(chan struct{}, 1), make(chan struct{})
		b.startWithState(alertBoundary{State: leases.StateFor(b.engine), beforeRaise: func(ctx context.Context, alert contract.AlertKind, subject string) error {
			if alert == kind && subject == string(*cmd.StageRunID) {
				select {
				case raising <- struct{}{}:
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
		stream := b.next(events)
		done := b.handle(cmd)
		b.waitFor("queued lease", func() bool { return b.service.WaitKind(*cmd.StageRunID) == contract.WaitKindBrokerWaiting })

		b.poll(50).recovering(t)
		b.pump()
		must(t, b.engine.RaiseAlert(t.Context(), kind, string(*cmd.StageRunID)))
		b.poll(50).recovering(t)
		b.waitFor("outage raise paused before write", func() bool {
			select {
			case <-raising:
				return true
			default:
				return false
			}
		})
		equal(t, b.activeAlert(kind, cmd), 1)

		stream.stream(t, transition(t, 50, 1))
		b.pump()
		// If the owner serializes the reads too, the recovery GET can
		// begin once the older raise finishes. If it is already in
		// flight, its successful reply races the paused raise.
		for _, call := range b.calls {
			if !call.taken && call.req.Context().Err() == nil && call.req.URL.Path == leasePath(50) {
				call.taken = true
				call.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "queued", 3))
				break
			}
		}
		b.pump()
		cleared := b.activeAlert(kind, cmd) == 0
		close(proceed)
		b.pump()
		if cleared && b.activeAlert(kind, cmd) != 0 {
			t.Fatal("delayed outage raise reopened the cleared alert")
		}
		b.waitFor("recovered lease and cleared alert", func() bool {
			for _, call := range b.calls {
				if !call.taken && call.req.Context().Err() == nil && call.req.URL.Path == leasePath(50) {
					call.taken = true
					call.json(t, http.StatusOK, "lease", b.view(cmd, 50, old, "queued", 3))
				}
			}
			return b.projection(cmd) == "waiting/3" &&
				b.service.WaitKind(*cmd.StageRunID) == contract.WaitKindBrokerWaiting &&
				b.activeAlert(kind, cmd) == 0
		})
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind=? AND subject=?", kind, *cmd.StageRunID), 1)
		b.unresolved(done)
	})
}
