package leases

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

// rescan rebuilds the baseline of history gen and then clears rescan_needed. A
// crash leaves the flag set, so the next start runs it again.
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

// baseline re-reads every open lease, reconciles every unresolved intent and
// releases what hostres still holds for ended runs.
func (m *Manager) baseline(ctx context.Context, gen int) error {
	open, err := m.state.OpenHostresRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range open {
		if err := m.until(ctx, gen, func() error { return m.reread(ctx, gen, run.LeaseID) }); err != nil {
			return err
		}
	}
	unresolved, err := m.state.UnresolvedHostresRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range unresolved {
		if err := m.until(ctx, gen, func() error { return m.reconcile(ctx, run.StageRunID) }); err != nil {
			return err
		}
	}
	var status *contractv1.Status
	err = m.until(ctx, gen, func() (err error) {
		status, _, err = send[contractv1.Status](ctx, m, request{
			method: http.MethodGet, path: "/v1/status", reply: "status.schema.json",
		})
		return err
	})
	if err != nil {
		return err
	}
	for _, lease := range status.Leases {
		if err := m.until(ctx, gen, func() error { return m.releaseEnded(ctx, lease) }); err != nil {
			return err
		}
	}
	defer m.notify()
	return m.state.CompleteHostresRescan(ctx, m.host, gen)
}

// until retries one rescan step while the rescan of history gen is still due.
func (m *Manager) until(ctx context.Context, gen int, step func() error) error {
	var delay time.Duration
	for {
		cursor, err := m.cursor(ctx)
		if err != nil {
			return err
		}
		if cursor.HistoryGen != gen || !cursor.RescanNeeded {
			return errStale
		}
		if err = step(); err == nil {
			return nil
		}
		report(ctx, "hostres_rescan_step_failed", err)
		delay = nextDelay(delay)
		if err := pause(ctx, nil, delay); err != nil {
			return err
		}
	}
}

// reread makes the current view of a recorded lease the baseline of history gen.
// A confirmed 404 is stored as unknown.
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
		return m.observe(ctx, run.StageRunID, gen, missing)
	case definitive(err):
		return m.state.RaiseAlert(ctx, contract.AlertKindHostresContract, string(run.StageRunID))
	case err != nil:
		return err
	}
	return m.observe(ctx, run.StageRunID, gen, got.lease)
}

// reconcile settles one unresolved intent as far as hostres can answer now. A run
// that still starts keeps an absent or refused intent for its own command.
func (m *Manager) reconcile(ctx context.Context, runID contract.UUID) error {
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil || run.RequestID == "" || run.LeaseID != "" {
		return err
	}
	gen, err := m.probe(ctx, run, accepts(run))
	if definitive(err) {
		if err := m.state.RaiseAlert(ctx, contract.AlertKindHostresContract, string(runID)); err != nil {
			return err
		}
	} else if !errors.Is(err, errAbsent) {
		return err
	}
	if !ended(run.State) {
		return nil
	}
	_, err = m.clearIntent(ctx, run, gen)
	return err
}

// releaseEnded releases a lease hostres still holds for an ended run. The run's
// stored view stays as it is (R-9c).
func (m *Manager) releaseEnded(ctx context.Context, lease contractv1.LeaseView) error {
	held := projectState(contract.HostresLeaseState(lease.State))
	if string(lease.Tenant) != tenant || terminal(held) {
		return nil
	}
	run, found, err := m.state.HostresRunByLease(ctx, contract.UUID(lease.LeaseID))
	if err != nil || !found || !ended(run.State) {
		return err
	}
	err = m.release(ctx, contract.UUID(lease.SessionID), run.LeaseID)
	if endedOtherwise(err) || answered(err, contractv1.ErrorCodeSessionEnded) {
		return nil
	}
	// A refused release, or a session whose secret is gone, cannot be retried.
	if definitive(err) || errors.Is(err, errNoSecret) {
		return m.state.RaiseAlert(ctx, contract.AlertKindHostresContract, string(run.StageRunID))
	}
	return err
}
