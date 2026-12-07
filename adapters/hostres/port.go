package hostres

import (
	"context"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

var _ broker.Broker = (*Manager)(nil)

// The broker port of the manager. Each call makes at most one step of what
// Handle makes in a loop, on the same durable facts, and needs Run running. A
// step that only moved the intent forward answers broker.ErrUnavailable, and the
// next call carries on.

// Request submits or replays the run's lease request.
func (m *Manager) Request(ctx context.Context, request broker.Request) (broker.Observation, error) {
	if m.isHalted() {
		return broker.Observation{}, broker.ErrUnavailable
	}
	run, err := m.state.HostresRun(ctx, request.RunID)
	if err != nil {
		return broker.Observation{}, err
	}
	if run.CommandID != request.RequestID {
		return broker.Observation{}, errors.New("hostres: not the start command of run " + string(request.RunID))
	}
	if run.LeaseID != "" {
		return current(run)
	}
	return m.pull(ctx, run)
}

// Observe reads the run's lease now, or carries an unresolved request on.
func (m *Manager) Observe(ctx context.Context, runID contract.UUID, _ contract.BrokerRef) (broker.Observation, error) {
	if m.isHalted() {
		return broker.Observation{}, broker.ErrUnavailable
	}
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil {
		return broker.Observation{}, err
	}
	if run.LeaseID == "" {
		return m.pull(ctx, run)
	}
	if m.isReady() && watched(run.Lease) {
		cursor, err := m.cursor(ctx)
		if err != nil {
			return broker.Observation{}, err
		}
		if _, err := m.refresh(ctx, cursor.HistoryGen, run.LeaseID, 0); err != nil && !errors.Is(err, errStale) {
			return broker.Observation{}, fmt.Errorf("%w: %w", broker.ErrUnavailable, err)
		}
		if err := m.publish(ctx, runID); err != nil {
			return broker.Observation{}, err
		}
	} else if watched(run.Lease) {
		return broker.Observation{}, fmt.Errorf("%w: %w", broker.ErrUnavailable, errNoSession)
	}
	if run, err = m.state.HostresRun(ctx, runID); err != nil {
		return broker.Observation{}, err
	}
	return current(run)
}

// Release abandons the run's lease or request.
func (m *Manager) Release(ctx context.Context, runID contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	if m.isHalted() {
		return broker.Observation{}, broker.ErrUnavailable
	}
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil {
		return broker.Observation{}, err
	}
	if run.LeaseID == "" && run.RequestID == "" {
		return nothingHeld(ref), nil
	}
	if run.LeaseID == "" && ended(run.State) {
		return m.abandonRequest(ctx, run)
	}
	outcome, err := m.once(ctx, run, m.stopStep)
	if err != nil {
		return broker.Observation{}, err
	}
	if outcome == OutcomeReleased {
		// The receipt is not a view: read what the lease became.
		return m.Observe(ctx, runID, ref)
	}
	return m.after(ctx, run, outcome)
}

// pull takes a run without a recorded lease one step on: towards a grant while it
// accepts one, towards its release once it does not.
func (m *Manager) pull(ctx context.Context, run Run) (broker.Observation, error) {
	next := m.startStep
	if !accepts(run) {
		next = m.stopStep
	}
	outcome, err := m.once(ctx, run, next)
	if err != nil {
		return broker.Observation{}, err
	}
	return m.after(ctx, run, outcome)
}

// once runs a single step, keeping the run's outage between calls so that its
// alert opens after the configured time.
func (m *Manager) once(ctx context.Context, run Run, next step) (Outcome, error) {
	m.mu.Lock()
	o := m.pulls[run.StageRunID]
	if o == nil {
		o = &outage{m: m, run: run.StageRunID}
		m.pulls[run.StageRunID] = o
	}
	m.mu.Unlock()
	defer m.setWait(run.StageRunID, "")
	changed := m.changes()
	o.seen = m.mark(run.StageRunID)
	outcome, err := next(ctx, o, run, changed)
	if err != nil || outcome == "" {
		return outcome, err
	}
	m.mu.Lock()
	delete(m.pulls, run.StageRunID)
	m.mu.Unlock()
	return outcome, o.clear(ctx)
}

// after turns the end of a step into the port's answer.
func (m *Manager) after(ctx context.Context, before Run, outcome Outcome) (broker.Observation, error) {
	run, err := m.state.HostresRun(ctx, before.StageRunID)
	if err != nil {
		return broker.Observation{}, err
	}
	switch {
	case outcome == outcomeLookupRefused:
		// The request stays unresolved, and the next call looks it up again.
		return broker.Observation{}, fmt.Errorf("%w: hostres refused to look up the request of run %s",
			broker.ErrUnavailable, before.StageRunID)
	case outcome == OutcomeRejected && before.LeaseID == "":
		// hostres answered that the request cannot succeed.
		return broker.Observation{}, fmt.Errorf("%w: run %s", broker.ErrRefused, before.StageRunID)
	case outcome == OutcomeRejected:
		// A refused release says nothing about the recorded lease.
		return broker.Observation{}, errors.New("hostres: hostres refused to release the lease of run " +
			string(before.StageRunID))
	case run.capacity != nil:
		return *run.capacity, nil
	case outcome == OutcomeAbsent:
		return nothingHeld(before.ref), nil
	default:
		return broker.Observation{}, fmt.Errorf("%w: the request of run %s is unresolved",
			broker.ErrUnavailable, before.StageRunID)
	}
}

// publish hands a confirmed grant to the worker.
func (m *Manager) publish(ctx context.Context, runID contract.UUID) error {
	run, ref, confirmed, err := m.confirmedGrant(ctx, runID)
	if err != nil || !confirmed || run.Job == nil {
		return err
	}
	_, err = m.handOff(ctx, runID, string(run.Job.Paths.RunDir), ref)
	return err
}

func current(run Run) (broker.Observation, error) {
	if run.capacity == nil {
		return broker.Observation{}, fmt.Errorf("%w: no view of run %s yet", broker.ErrUnavailable, run.StageRunID)
	}
	return *run.capacity, nil
}

// nothingHeld is the answer for a request hostres never recorded.
func nothingHeld(ref contract.BrokerRef) broker.Observation {
	reason := contract.BrokerReasonReleased
	return broker.Observation{Ref: ref, Status: contract.BrokerStatusEnded, Reason: &reason, Settled: true}
}
