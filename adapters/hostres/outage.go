package hostres

import (
	"context"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// own makes the caller the single owner, until release, of what this process
// changes about runs: their lease.json, their hostres alerts and the history
// reset. Such a change is decided and applied under it. One owner serves every
// run, as the engine's writer does; the holder never waits for the broker.
func (m *Manager) own(ctx context.Context) (release func(), err error) {
	select {
	case m.owner <- struct{}{}:
		return func() { <-m.owner }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// mark stamps what is known about a run: it moves with every broker answer about
// the run and every history reset. A failure of a call sent at an older mark is
// evidence of nothing.
func (m *Manager) mark(run contract.UUID) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.answered[run] + m.resets
}

// send assigns the next lease read of a run its send order, used by unreadable
// and readable to tell a read's failure from a read sent after it answering
// first (L-8).
func (m *Manager) send(run contract.UUID) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent[run]++
	return m.sent[run]
}

// outage tracks how long one command has gone without a definitive answer.
type outage struct {
	m   *Manager
	run contract.UUID
	// seen is the run's mark when the current step began.
	seen  int
	since time.Time
	delay time.Duration
}

// wait shows broker_unavailable, raises broker_unreachable once the configured
// time has passed, and backs off. It fails only when ctx ends or the alert
// cannot be recorded.
func (o *outage) wait(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	report(ctx, "hostres_unavailable", cause)
	if o.since.IsZero() {
		o.since = time.Now()
	}
	o.m.setWait(o.run, contract.WaitKindBrokerUnavailable)
	if err := o.raise(ctx); err != nil {
		return err
	}
	o.delay = nextDelay(o.delay)
	return pause(ctx, nil, o.delay)
}

func (o *outage) raise(ctx context.Context) error {
	release, err := o.m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	if o.m.mark(o.run) != o.seen {
		return nil
	}
	return o.m.alertOutage(ctx, o.run, o.since)
}

// clear ends the outage after a definitive answer, including one left open by an
// earlier attempt or command of the run.
func (o *outage) clear(ctx context.Context) error {
	o.since, o.delay = time.Time{}, 0
	o.m.setWait(o.run, "")
	release, err := o.m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	o.m.mu.Lock()
	o.m.answered[o.run]++
	delete(o.m.down, o.run)
	o.m.mu.Unlock()
	return o.m.state.ClearAlert(ctx, contract.AlertKindBrokerUnreachable, string(o.run))
}

// alertOutage raises broker_unreachable for a run whose outage began at since,
// once the configured time has passed. The caller holds the owner.
func (m *Manager) alertOutage(ctx context.Context, run contract.UUID, since time.Time) error {
	if time.Since(since) < time.Duration(m.cfg.AlertAfterS)*time.Second {
		return nil
	}
	return m.state.RaiseAlert(ctx, contract.AlertKindBrokerUnreachable, string(run))
}

// unreadable counts a failed read of a run's recorded lease, sent at order seq,
// into the run's outage: any wait of the run shows broker_unavailable, and
// broker_unreachable follows once the configured time has passed. A read cut off
// by ctx is not a failure. It is stale, and counts nothing, once a read sent
// after it has already been answered (L-8): an answer to a read sent
// before it is no evidence about it.
func (m *Manager) unreadable(ctx context.Context, run contract.UUID, seq int) error {
	if ctx.Err() != nil {
		return nil
	}
	release, err := m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	m.mu.Lock()
	if m.newestRead[run] > seq {
		m.mu.Unlock()
		return nil
	}
	since, ok := m.down[run]
	if !ok {
		since = time.Now()
		m.down[run] = since
	}
	delete(m.up, run)
	m.mu.Unlock()
	return m.alertOutage(ctx, run, since)
}

// readable ends a run's read outage after an answered read of its lease, sent at
// order seq. The alert is closed on the first answer after a failure, and on the
// first of this process; later answers leave a command's own alert alone.
func (m *Manager) readable(ctx context.Context, run contract.UUID, seq int) error {
	release, err := m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	m.mu.Lock()
	up := m.up[run]
	m.answered[run]++
	if seq > m.newestRead[run] {
		m.newestRead[run] = seq
	}
	delete(m.down, run)
	m.mu.Unlock()
	if up {
		return nil
	}
	if err := m.state.ClearAlert(ctx, contract.AlertKindBrokerUnreachable, string(run)); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.up[run] = true
	return nil
}
