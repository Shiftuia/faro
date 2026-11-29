package leases

import (
	"context"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// outage tracks how long one command has gone without a definitive answer.
type outage struct {
	m     *Manager
	run   contract.UUID
	since time.Time
	delay time.Duration
}

// wait shows hostres_unavailable, raises hostres_unreachable once the configured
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
	o.m.setWait(o.run, contract.WaitKindHostresUnavailable)
	if err := o.m.alertOutage(ctx, o.run, o.since); err != nil {
		return err
	}
	o.delay = nextDelay(o.delay)
	return pause(ctx, nil, o.delay)
}

// clear ends the outage after a definitive answer, including one left open by an
// earlier attempt or command of the run.
func (o *outage) clear(ctx context.Context) error {
	o.since, o.delay = time.Time{}, 0
	o.m.setWait(o.run, "")
	return o.m.state.ClearAlert(ctx, contract.AlertKindHostresUnreachable, string(o.run))
}

// alertOutage raises hostres_unreachable for a run whose outage began at since,
// once the configured time has passed.
func (m *Manager) alertOutage(ctx context.Context, run contract.UUID, since time.Time) error {
	if time.Since(since) < time.Duration(m.cfg.AlertAfterS)*time.Second {
		return nil
	}
	return m.state.RaiseAlert(ctx, contract.AlertKindHostresUnreachable, string(run))
}

// unreadable counts a failed read of a run's recorded lease into the run's
// outage: any wait of the run shows hostres_unavailable, and hostres_unreachable
// follows once the configured time has passed. A read cut off by ctx is not a
// failure.
func (m *Manager) unreadable(ctx context.Context, run contract.UUID) error {
	if ctx.Err() != nil {
		return nil
	}
	m.mu.Lock()
	since, ok := m.down[run]
	if !ok {
		since = time.Now()
		m.down[run] = since
	}
	delete(m.up, run)
	m.mu.Unlock()
	return m.alertOutage(ctx, run, since)
}

// readable ends a run's read outage after an answered read of its lease. The alert
// is closed on the first answer after a failure, and on the first of this
// process; later answers leave a command's own alert alone.
func (m *Manager) readable(ctx context.Context, run contract.UUID) error {
	m.mu.Lock()
	up := m.up[run]
	delete(m.down, run)
	m.mu.Unlock()
	if up {
		return nil
	}
	if err := m.state.ClearAlert(ctx, contract.AlertKindHostresUnreachable, string(run)); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.up[run] = true
	return nil
}
