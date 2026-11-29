package leases

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

// rescan rebuilds the baseline of history gen and then clears rescan_needed,
// retrying until every step has a confirmed disposition. A crash leaves the flag
// set, so the next start runs it again.
func (m *Manager) rescan(ctx context.Context, gen int) {
	var delay time.Duration
	for {
		err := m.baseline(ctx, gen)
		if err == nil || errors.Is(err, errStale) {
			return
		}
		report(ctx, "hostres_rescan_failed", err)
		delay = nextDelay(delay)
		if pause(ctx, nil, delay) != nil {
			return
		}
	}
}

// baseline is one pass of a rescan: it re-reads every open lease not yet read in
// history gen, reconciles every unresolved intent and releases what hostres still
// holds for ended runs. It completes the rescan only if no step failed; a failed
// step does not keep the others from running.
func (m *Manager) baseline(ctx context.Context, gen int) error {
	if err := m.due(ctx, gen); err != nil {
		return err
	}
	open, err := m.state.OpenHostresRuns(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, run := range open {
		if run.Lease == nil || run.LeaseGen != gen {
			failed = append(failed, m.reread(ctx, gen, run.LeaseID))
		}
	}
	unresolved, err := m.state.UnresolvedHostresRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range unresolved {
		failed = append(failed, m.reconcile(ctx, run.StageRunID))
	}
	failed = append(failed, m.releaseHeld(ctx, gen))
	if err := errors.Join(failed...); err != nil {
		return err
	}
	defer m.notify()
	return m.state.CompleteHostresRescan(ctx, m.host, gen)
}

// due returns errStale unless the rescan of history gen is still due.
func (m *Manager) due(ctx context.Context, gen int) error {
	cursor, err := m.cursor(ctx)
	if err == nil && (cursor.HistoryGen != gen || !cursor.RescanNeeded) {
		err = errStale
	}
	return err
}

// reread makes the current view of a recorded lease the baseline of history gen.
// A confirmed 404 is stored as unknown; a failed or refused read decides nothing.
func (m *Manager) reread(ctx context.Context, gen int, leaseID contract.UUID) error {
	run, found, err := m.state.HostresRunByLease(ctx, leaseID)
	if err != nil || !found {
		return err
	}
	got, err := m.read(ctx, run, nil, 0)
	switch {
	case answered(err, contractv1.ErrorCodeUnknownLease):
		missing := contract.HostresLease{LeaseID: run.LeaseID, SessionID: run.SessionID}
		if run.Lease != nil {
			missing = *run.Lease
		}
		missing.State = contract.HostresLeaseStateUnknown
		err = m.observe(ctx, run.StageRunID, gen, missing)
	case err != nil:
		return errors.Join(m.refused(ctx, run.StageRunID, err), m.unreadable(ctx, run.StageRunID))
	default:
		err = m.accept(ctx, run, gen, got)
	}
	if err != nil {
		return err
	}
	return m.readable(ctx, run.StageRunID)
}

// refused raises hostres_contract for a failure that retrying alone cannot
// settle: a definitive refusal, or a session whose secret is gone. It always
// returns the failure, since an alert is not a disposition.
func (m *Manager) refused(ctx context.Context, runID contract.UUID, err error) error {
	if !definitive(err) && !errors.Is(err, errNoSecret) {
		return err
	}
	return errors.Join(err, m.state.RaiseAlert(ctx, contract.AlertKindHostresContract, string(runID)))
}

// reconcile settles one unresolved intent from a view or a confirmed 404. A run
// that still starts keeps an absent intent for its own command. An ended run has
// recorded its outcome, so its intent goes once hostres holds nothing for it.
func (m *Manager) reconcile(ctx context.Context, runID contract.UUID) error {
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil || run.RequestID == "" || run.LeaseID != "" {
		return err
	}
	gen, got, err := m.probe(ctx, run, accepts(run))
	switch {
	case err == nil:
		if !terminal(got.lease.State) {
			return nil
		}
	case errors.Is(err, errAbsent):
	case ended(run.State) && answered(err, contractv1.ErrorCodeUnknownSession):
		// hostres has forgotten the session, as it does 180 days after its leases end.
	default:
		return m.refused(ctx, runID, err)
	}
	if !ended(run.State) {
		return nil
	}
	_, err = m.clearIntent(ctx, run, gen)
	return err
}

// releaseHeld releases what the broker status still shows held for ended runs. A
// status read in a history that has moved on releases nothing.
func (m *Manager) releaseHeld(ctx context.Context, gen int) error {
	status, _, err := send[contractv1.Status](ctx, m, request{
		method: http.MethodGet, path: "/v1/status", reply: "status.schema.json",
	})
	if err != nil {
		return err
	}
	var failed []error
	for _, lease := range status.Leases {
		if err := m.due(ctx, gen); err != nil {
			return err
		}
		failed = append(failed, m.releaseEnded(ctx, lease))
	}
	return errors.Join(failed...)
}

// releaseEnded releases a lease hostres still holds for an ended run, only when
// the run records exactly that session and lease. The run's stored view stays as
// it is (R-9c). An unknown_lease answer settles nothing: the next pass asks for
// the status again.
func (m *Manager) releaseEnded(ctx context.Context, lease contractv1.LeaseView) error {
	held := projectState(contract.HostresLeaseState(lease.State))
	if string(lease.Tenant) != tenant || terminal(held) {
		return nil
	}
	sessionID, leaseID := contract.UUID(lease.SessionID), contract.UUID(lease.LeaseID)
	run, found, err := m.state.HostresRunByLease(ctx, leaseID)
	if err != nil || !found || !ended(run.State) || run.SessionID != sessionID || run.LeaseID != leaseID {
		return err
	}
	err = m.release(ctx, sessionID, leaseID)
	if err == nil || endedOtherwise(err) || answered(err, contractv1.ErrorCodeSessionEnded) {
		return nil
	}
	return m.refused(ctx, run.StageRunID, err)
}
