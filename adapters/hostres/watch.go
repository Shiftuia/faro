package hostres

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// longPoll is the wait_s of a watcher read.
const longPoll = 30 * time.Second

// hostres must hold a lease read at least that long.
const _ = uint(wire.MaxLeasePollSeconds - longPoll/time.Second)

// errContradiction is a recorded lease answered with another session or request.
var errContradiction = errors.New("hostres: hostres contradicts the recorded lease")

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
// positive wait long-polls past the stored revision. A lease hostres no longer
// knows, an answer that contradicts the record, or a revision below the stored
// one from another broker instance than the stored view's is a history rollback.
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
	if cursor.HistoryGen != gen || !found || (run.Lease != nil && terminal(run.Lease.State)) {
		return false, errStale
	}
	stored := -1
	if run.Lease != nil {
		stored = run.Lease.Rev
	}
	query := url.Values{}
	if wait > 0 {
		query.Set("wait_s", strconv.Itoa(int(wait/time.Second)))
		if stored >= 0 {
			query.Set("since_rev", strconv.Itoa(stored))
		}
	}
	seq := m.send(run.StageRunID)
	got, err := m.read(ctx, run, query, wait)
	switch {
	case answered(err, wire.ErrorCodeUnknownLease), errors.Is(err, errContradiction):
		m.rolledBack(gen)
	case errors.Is(err, errStale):
		return false, err
	case err != nil:
		return false, errors.Join(err, m.unreadable(ctx, run.StageRunID, seq))
	case got.lease.Rev < stored:
		// Revisions only grow within one history. From the broker instance the
		// stored view came from, a lower one is a stale answer and changes nothing.
		// The cursor may have moved to a later instance since, so it is not asked.
		health, err := m.health(ctx)
		if err != nil {
			return false, err
		}
		source := m.instance
		if run.Lease.InstanceID != "" {
			source = run.Lease.InstanceID
		}
		if contract.UUID(health.InstanceID) != source {
			m.rolledBack(gen)
		}
	default:
		advanced = stored >= 0 && got.lease.Rev > stored
		if err := m.accept(ctx, run, gen, got); err != nil {
			return false, err
		}
	}
	return advanced, m.readable(ctx, run.StageRunID, seq)
}

// terminal reports a view that is no longer watched. A lease lost to a history
// rollback is stored as unknown and is not watched either.
func terminal(state wire.LeaseState) bool {
	return !waiting(state) && state != wire.LeaseStateDraining
}

// read fetches a run's recorded lease with its session's secret.
func (m *Manager) read(
	ctx context.Context,
	run Run,
	query url.Values,
	wait time.Duration,
) (answer, error) {
	admitted, secret, release, ok := m.hold(ctx, run.SessionID)
	if !ok {
		return answer{}, errNoSecret
	}
	defer release()
	got, err := m.fetch(admitted, request{
		method: http.MethodGet, path: "/v1/leases/" + string(run.LeaseID), query: query, secret: secret, wait: wait,
	})
	err = cutOff(admitted, err)
	switch {
	case err != nil:
	case got.lease.LeaseID != run.LeaseID:
		err = errors.New("hostres: hostres answered for another lease")
	case got.lease.SessionID != run.SessionID || got.requestID != run.RequestID:
		err = errContradiction
	}
	return got, err
}

// observe records a view read in history gen; the engine drops it if the history
// has since moved.
func (m *Manager) observe(ctx context.Context, runID contract.UUID, gen int, got answer) error {
	defer m.notify()
	return m.state.ObserveHostresLease(ctx, m.host, runID, gen,
		Observed{Lease: got.lease, Seq: got.seq, Slice: got.slice})
}

// rolledBack asks the session keeper to end history gen. Whoever saw the rollback
// sees it again on its next call, so a request that finds one pending is dropped.
func (m *Manager) rolledBack(gen int) {
	select {
	case m.rollback <- gen:
	default:
	}
}
