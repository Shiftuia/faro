package leases

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

// longPoll is the wait_s of a watcher read; hostres accepts up to 60.
const longPoll = 30 * time.Second

// poll long-polls one open lease of history gen until ctx ends.
func (m *Manager) poll(ctx context.Context, gen int, leaseID contract.UUID) {
	var delay time.Duration
	for ctx.Err() == nil {
		advanced, err := m.refresh(ctx, gen, leaseID, longPoll)
		switch {
		case err != nil:
			report(ctx, "hostres_watch_failed", err)
			delay = nextDelay(delay)
		case advanced:
			delay = 0
			continue
		default:
			// An answer with nothing newer must not become a busy loop.
			delay = time.Second
		}
		_ = pause(ctx, nil, delay)
	}
}

// refresh reads one recorded lease and applies the answer in history gen; a
// positive wait long-polls past the stored revision. A view older than the one
// stored before the read, or a lease hostres no longer knows, is a history loss.
// advanced reports a revision above the stored one.
func (m *Manager) refresh(
	ctx context.Context,
	gen int,
	leaseID contract.UUID,
	wait time.Duration,
) (advanced bool, err error) {
	cursor, err := m.cursor(ctx)
	if err != nil {
		return false, err
	}
	run, found, err := m.state.HostresRunByLease(ctx, leaseID)
	if err != nil {
		return false, err
	}
	stale := cursor.HistoryGen != gen || cursor.RescanNeeded
	if stale || !found || (run.Lease != nil && terminal(run.Lease.State)) {
		return false, errStale
	}
	stored := -1
	if run.Lease != nil && run.LeaseGen == gen {
		stored = run.Lease.Rev
	}
	query := url.Values{}
	if wait > 0 {
		query.Set("wait_s", strconv.Itoa(int(wait/time.Second)))
		if stored >= 0 {
			query.Set("since_rev", strconv.Itoa(stored))
		}
	}
	got, err := m.read(ctx, run, query, wait)
	missing := answered(err, contractv1.ErrorCodeUnknownLease)
	if err != nil && !missing {
		return false, errors.Join(err, m.unreadable(ctx, run.StageRunID))
	}
	if missing || got.lease.Rev < stored {
		err = m.reset(ctx, gen)
	} else {
		advanced = stored >= 0 && got.lease.Rev > stored
		err = m.accept(ctx, run, gen, got)
	}
	if err != nil {
		return false, err
	}
	return advanced, m.readable(ctx, run.StageRunID)
}

// terminal reports a view that is no longer watched. A confirmed 404 is stored as
// unknown and is not watched either.
func terminal(state contract.HostresLeaseState) bool {
	return !waiting(state) && state != contract.HostresLeaseStateDraining
}

// read fetches a run's recorded lease with its session's secret.
func (m *Manager) read(
	ctx context.Context,
	run contract.HostresRun,
	query url.Values,
	wait time.Duration,
) (answer, error) {
	secret, release, ok := m.hold(run.SessionID)
	if !ok {
		return answer{}, errNoSecret
	}
	defer release()
	got, err := m.fetch(ctx, request{
		method: http.MethodGet, path: "/v1/leases/" + string(run.LeaseID), query: query, secret: secret, wait: wait,
	})
	if err == nil && (got.lease.LeaseID != run.LeaseID || got.lease.SessionID != run.SessionID ||
		got.requestID != run.RequestID) {
		err = errors.New("leases: hostres answered for another lease")
	}
	return got, err
}

// observe records a view read in history gen; the engine drops it if the history
// has since moved.
func (m *Manager) observe(ctx context.Context, runID contract.UUID, gen int, lease contract.HostresLease) error {
	defer m.notify()
	return m.state.ObserveHostresLease(ctx, m.host, runID, contract.EventPayloadStageRunLeaseObserved{
		HistoryGen: gen, Lease: lease,
	})
}

// reset starts a new history after a loss seen in observedGen.
func (m *Manager) reset(ctx context.Context, observedGen int) error {
	defer m.notify()
	return m.state.ResetHostresHistory(ctx, m.host, observedGen)
}
