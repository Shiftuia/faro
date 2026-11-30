package step8_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// AC-4, G-1b, G-2g. The request crosses the old connection before the
// daemon dies. The new daemon's ordered probe must consider that request
// whether it is still a job or already a unit when systemd answers.
func TestRestartProbesSubmissionFromDeadDaemon(t *testing.T) {
	for _, atProbe := range []string{"pending-job", "active-unit"} {
		t.Run(atProbe, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "hostres")
				defer b.close()
				delayed := delayFirstSubmission(b)
				b.boot()
				j := b.start(b.intake("cross-daemon-submission"), "execute")
				b.until("start submitted by the old daemon", func() bool { return len(delayed.sent) == 1 })
				b.noEnd(j)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				want(t, b.units.callCounts().starts, 0)
				want(t, b.units.live(unitName(j)), false)
				b.shutdown()
				b.boot()
				b.redispatch(j.StageRunID)
				b.until("new daemon probing the old submission", func() bool { return len(delayed.probing) == 1 })
				b.noEnd(j)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				want(t, b.units.callCounts().starts, 0)

				delayed.publish(b, j, atProbe == "active-unit")
				if atProbe == "pending-job" {
					b.noEnd(j)
					want(t, b.countEvent(j, "stage_run.started"), 0)
					want(t, b.process.count(), 0)
					b.units.activate(j)
				}
				want(t, b.started(j, true, true, 2).BrokerRef != nil, true)
				b.finish(j)
				b.terminal(j, "succeeded", "")
				b.hasResult(j)
				b.settled(j, "released")
				want(t, b.units.callCounts().starts, 1)
				want(t, b.process.count(), 1)
				want(t, b.server.releaseCount(), 1)
			})
		})
	}
}

// deferredStart is an ordered Systemd-port fixture. Submission reaches the
// service before the caller dies. It survives the caller without a visible
// job, and the service cannot return an ordered probe until it publishes it.
type deferredStart struct {
	*unitFake
	sent     chan worker.UnitSpec
	probing  chan struct{}
	visible  chan struct{}
	original string
}

func delayFirstSubmission(b *lab) *deferredStart {
	s := &deferredStart{
		unitFake: b.units, sent: make(chan worker.UnitSpec, 1),
		probing: make(chan struct{}, 1), visible: make(chan struct{}),
	}
	b.systemd = s
	b.units.startMode = "hold"
	return s
}

func (s *deferredStart) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	s.mu.Lock()
	first := s.original == ""
	if first {
		s.original = spec.Name
	}
	duplicate := !first && s.original == spec.Name
	s.mu.Unlock()
	if duplicate {
		s.t.Error("daemon submitted a second start before accounting for the first")
		return errors.New("duplicate start submission")
	}
	if !first {
		return s.unitFake.StartTransientUnit(ctx, spec)
	}
	s.checkUnit(spec)
	s.sent <- spec
	<-ctx.Done()
	return ctx.Err()
}

func (s *deferredStart) ListJobs(ctx context.Context) ([]worker.UnitJob, error) {
	s.mu.Lock()
	sent := s.original != ""
	s.mu.Unlock()
	if !sent {
		return s.unitFake.ListJobs(ctx)
	}
	select {
	case <-s.visible:
	default:
		select {
		case s.probing <- struct{}{}:
		default:
		}
		select {
		case <-s.visible:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.unitFake.ListJobs(ctx)
}

func (s *deferredStart) publish(b *lab, j contract.Job, active bool) {
	t := b.t
	t.Helper()
	spec := <-s.sent
	err := s.unitFake.StartTransientUnit(t.Context(), spec)
	want(t, errors.Is(err, context.DeadlineExceeded), true)
	if active {
		s.activate(j)
	}
	s.mu.Lock()
	s.startMode = ""
	s.mu.Unlock()
	close(s.visible)
}
