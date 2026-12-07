package hostres

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// reclaimer releases, once per Run, what the heartbeat that resumed the session
// listed and no live run of faro's owns. It runs beside the keeper, so a slow
// lookup never delays a heartbeat: hostres would expire the session, and with it
// the capacity of the runs that are alive. A failed pass waits for the next
// heartbeat's list.
func (m *Manager) reclaimer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case held := <-m.listed:
			if err := m.reclaim(ctx, held); err != nil {
				report(ctx, "hostres_reclaim_failed", err)
				continue
			}
			m.reclaimed.Store(true)
			return
		}
	}
}

// reclaim releases the leases of the session that no live run owns, as a run
// that ended without its release leaves them (a grant faro never recorded stays
// charged for as long as the session lives). A live run owns the lease it
// recorded and the one its submit intent may have obtained: the heartbeat does
// not name requests, so an unrecorded lease is read first. An ended run owns
// nothing: its lease or request is given back through the capacity pass, which
// settles it. A failed call leaves the rest for the next attempt; a lease that
// ended meanwhile is done.
func (m *Manager) reclaim(ctx context.Context, held []wire.LeaseBrief) error {
	held = slices.DeleteFunc(slices.Clone(held), func(l wire.LeaseBrief) bool { return !waiting(l.State) })
	if len(held) == 0 || m.isHalted() {
		return nil
	}
	current, ok := m.currentSession()
	if !ok {
		return errNoSession
	}
	runs, err := m.state.OpenHostresIntents(ctx)
	if err != nil {
		return err
	}
	leases, requests := map[contract.UUID]bool{}, map[string]bool{}
	for _, run := range runs {
		if !ended(run.State) {
			leases[run.LeaseID], requests[run.RequestID] = true, true
		}
	}
	var failures []error
	for _, l := range held {
		if leases[contract.UUID(l.LeaseID)] {
			continue
		}
		failures = append(failures, m.releaseUnowned(ctx, current.ID, contract.UUID(l.LeaseID), requests))
	}
	return errors.Join(failures...)
}

func (m *Manager) releaseUnowned(ctx context.Context, sessionID, leaseID contract.UUID, requests map[string]bool) error {
	admitted, secret, done, ok := m.hold(ctx, sessionID)
	if !ok {
		return errNoSecret
	}
	defer done()
	got, err := m.fetch(admitted, request{
		method: http.MethodGet, path: "/v1/leases/" + string(leaseID), secret: secret,
	})
	if err = cutOff(admitted, err); err != nil {
		return err
	}
	if requests[got.requestID] {
		return nil
	}
	return m.giveBack(ctx, sessionID, got)
}

// abandonRequest gives back what the unanswered request of an ended run may have
// obtained, and answers that the broker holds nothing for the run. It looks the
// request up and never replays it: a replay could grant what no run asks for.
func (m *Manager) abandonRequest(ctx context.Context, run Run) (broker.Observation, error) {
	unavailable := func(err error) (broker.Observation, error) {
		return broker.Observation{}, fmt.Errorf("%w: %w", broker.ErrUnavailable, err)
	}
	if !m.isReady() {
		return unavailable(errNoSession)
	}
	// hostres ends the leases of an ended session itself.
	if m.live(run.SessionID) {
		if err := m.releaseRequest(ctx, run); err != nil {
			return unavailable(err)
		}
	}
	return nothingHeld(run.ref), nil
}

func (m *Manager) releaseRequest(ctx context.Context, run Run) error {
	admitted, secret, done, ok := m.hold(ctx, run.SessionID)
	if !ok {
		return errNoSecret
	}
	defer done()
	got, err := m.fetch(admitted, request{
		method: http.MethodGet, path: "/v1/sessions/" + string(run.SessionID) + "/lease",
		query: url.Values{"request_id": {run.RequestID}}, secret: secret,
	})
	if answered(err, wire.ErrorCodeUnknownLease) {
		return nil
	}
	if err = cutOff(admitted, err); err != nil {
		return err
	}
	return m.giveBack(ctx, run.SessionID, got)
}

// giveBack releases a lease read as still wanted by nobody; one that ended
// meanwhile, or that hostres no longer knows, is already given back.
func (m *Manager) giveBack(ctx context.Context, sessionID contract.UUID, got answer) error {
	if !waiting(got.lease.State) {
		return nil
	}
	err := m.release(ctx, sessionID, got.lease.LeaseID)
	if endedOtherwise(err) || answered(err, wire.ErrorCodeUnknownLease) {
		return nil
	}
	return err
}
