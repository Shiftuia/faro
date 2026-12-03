package hostres

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// Outcome is what hostres holds for a handled command.
type Outcome string

// The outcomes of Handle. A start ends granted, terminal (draining included) or
// rejected; a stop ends released, absent, terminal or rejected.
const (
	OutcomeGranted  Outcome = "granted"
	OutcomeTerminal Outcome = "terminal"
	OutcomeRejected Outcome = "rejected"
	OutcomeReleased Outcome = "released"
	OutcomeAbsent   Outcome = "absent"
)

// outcomeLookupRefused is a step's rejection of a lookup by request rather than
// of the request: Handle reports it as OutcomeRejected, but it says nothing about
// what hostres holds, so the port must not answer that nothing is held.
const outcomeLookupRefused Outcome = "lookup_refused"

// ErrInterrupted ends a start whose run stopped accepting a grant.
var ErrInterrupted = errors.New("hostres: the start was interrupted before a grant")

var (
	// errAbsent is hostres confirming that a request never landed in its session.
	errAbsent       = errors.New("hostres: hostres has no lease for the request")
	errSessionEnded = errors.New("hostres: the hostres session ended")
	errNoSession    = errors.New("hostres: no usable hostres session")
	errNoSecret     = errors.New("hostres: the session secret is not in the sessions file")
	errLookup       = errors.New("hostres: lookup by request")
)

// Handle carries a claimed start_job or stop_job through hostres. It retries an
// unreachable or ambiguous broker without bound, until ctx ends.
func (m *Manager) Handle(ctx context.Context, command contract.CommandRecord, _ int64) (Outcome, error) {
	if command.StageRunID == nil {
		return "", errors.New("hostres: command " + string(command.ID) + " names no stage run")
	}
	o := &outage{m: m, run: *command.StageRunID}
	defer m.setWait(o.run, "")
	switch command.Kind {
	case contract.CommandKindStartJob:
		return m.drive(ctx, o, m.startStep)
	case contract.CommandKindStopJob:
		return m.drive(ctx, o, m.stopStep)
	case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		return "", errors.New("hostres: not a lease command: " + string(command.Kind))
	default:
		return "", errors.New("hostres: unknown command kind " + string(command.Kind))
	}
}

// step advances a command by at most one broker call from freshly read state. An
// empty outcome with no error asks for another step.
type step func(context.Context, *outage, Run, <-chan struct{}) (Outcome, error)

func (m *Manager) drive(ctx context.Context, o *outage, next step) (Outcome, error) {
	for {
		changed := m.changes()
		o.seen = m.mark(o.run)
		run, err := m.state.HostresRun(ctx, o.run)
		if err != nil {
			return "", err
		}
		outcome, err := next(ctx, o, run, changed)
		if err != nil {
			return "", err
		}
		if outcome == outcomeLookupRefused {
			outcome = OutcomeRejected
		}
		if outcome == OutcomeGranted {
			// awaitGrant closed the alert before its last check; no write may follow it.
			return outcome, nil
		}
		if outcome != "" {
			// A resolved command closes the outage alert, whichever attempt opened it.
			return outcome, o.clear(ctx)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
}

func (m *Manager) startStep(
	ctx context.Context,
	o *outage,
	run Run,
	changed <-chan struct{},
) (Outcome, error) {
	switch {
	case ended(run.State):
		return "", ErrInterrupted
	case run.Lease != nil && !waiting(run.Lease.State):
		return OutcomeTerminal, nil
	case !accepts(run):
		return "", ErrInterrupted
	case m.isHalted():
		return "", o.wait(ctx, errHalted)
	case !m.isReady():
		return "", o.wait(ctx, errNoSession)
	case run.LeaseID != "":
		return m.awaitGrant(ctx, o, run, changed)
	case run.RequestID == "":
		cursor, err := m.cursor(ctx)
		if err != nil {
			return "", err
		}
		return "", m.bind(ctx, o, run, cursor.HistoryGen)
	}
	gen, _, err := m.probe(ctx, run, true)
	if errors.Is(err, errAbsent) {
		// Confirmed absent in history gen: the request may move to a live session.
		return "", m.bind(ctx, o, run, gen)
	}
	return m.settle(ctx, o, gen, err)
}

// awaitGrant waits on a recorded lease, which only the watcher reads, and hands
// the worker its grant once that is confirmed.
func (m *Manager) awaitGrant(
	ctx context.Context,
	o *outage,
	run Run,
	changed <-chan struct{},
) (Outcome, error) {
	// The session is up again, which ends an outage this command saw.
	if !o.since.IsZero() {
		if err := o.clear(ctx); err != nil {
			return "", err
		}
	}
	_, _, confirmed, err := m.confirmedGrant(ctx, o.run)
	if err != nil {
		return "", err
	}
	if !confirmed {
		if run.Lease != nil {
			m.setWait(o.run, contract.WaitKindBrokerWaiting)
		}
		return "", pause(ctx, changed, syncInterval)
	}
	if err := o.clear(ctx); err != nil {
		return "", err
	}
	// The session may have rotated during that writer turn.
	run, ref, confirmed, err := m.confirmedGrant(ctx, o.run)
	if err != nil || !confirmed {
		return "", err
	}
	if run.Job == nil {
		return "", errors.New("hostres: run " + string(run.StageRunID) + " has no start_job")
	}
	handed, err := m.handOff(ctx, o.run, string(run.Job.Paths.RunDir), ref)
	if err != nil || !handed {
		return "", err
	}
	return OutcomeGranted, nil
}

// confirmedGrant reads the run afresh and reports whether its grant may be handed
// off now: this process read it, the current session holds it, and the run still
// accepts it. It returns the run and the reference of the grant.
func (m *Manager) confirmedGrant(
	ctx context.Context,
	runID contract.UUID,
) (Run, LeaseRef, bool, error) {
	var none LeaseRef
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil {
		return run, none, false, err
	}
	kept, read := m.grantOf(runID)
	ref := kept.ref
	if !read || !accepts(run) || run.Lease == nil || run.Lease.State != wire.LeaseStateGranted ||
		ref.LeaseID != run.LeaseID || ref.SessionID != run.SessionID || !m.live(run.SessionID) {
		return run, none, false, nil
	}
	return run, ref, true, nil
}

// bind persists (current session, request id) before anything is submitted.
func (m *Manager) bind(ctx context.Context, o *outage, run Run, gen int) error {
	if run.Job == nil {
		return errors.New("hostres: run " + string(run.StageRunID) + " has no start_job")
	}
	current, ok := m.currentSession()
	if !ok || current.ID == run.SessionID {
		return o.wait(ctx, errNoSession)
	}
	// Held, but nothing is sent: the intent is fenced by gen instead.
	_, _, release, ok := m.hold(ctx, current.ID)
	if !ok {
		return o.wait(ctx, errNoSecret)
	}
	defer release()
	_, err := m.state.SetHostresIntent(ctx, IntentChange{
		HostID: m.host, StageRunID: run.StageRunID, RequestID: string(run.CommandID),
		From: run.SessionID, To: current.ID, HistoryGen: gen,
	})
	return err
}

func (m *Manager) clearIntent(ctx context.Context, run Run, gen int) (bool, error) {
	return m.state.SetHostresIntent(ctx, IntentChange{
		HostID: m.host, StageRunID: run.StageRunID, RequestID: run.RequestID, From: run.SessionID, HistoryGen: gen,
	})
}

// settle handles what a start and a stop share after probing an intent in history
// gen.
func (m *Manager) settle(ctx context.Context, o *outage, gen int, err error) (Outcome, error) {
	switch {
	case err == nil:
		return "", m.recorded(ctx, o)
	case errors.Is(err, errSessionEnded):
		return "", nil
	case errors.Is(err, errStale):
		// The history moved on under the probe; the run is read again after it.
		return "", pause(ctx, nil, syncInterval)
	case definitive(err):
		// The intent stays: until the run records its outcome, it is what keeps a
		// restart from submitting the rejected request in another session.
		outcome, failed := m.rejected(ctx, o, gen)
		if outcome == OutcomeRejected && errors.Is(err, errLookup) {
			outcome = outcomeLookupRefused
		}
		return outcome, failed
	default:
		return "", o.wait(ctx, err)
	}
}

// recorded follows an answered probe. A view the engine did not record, because
// the history moved, is asked for again, but not in a busy loop.
func (m *Manager) recorded(ctx context.Context, o *outage) error {
	if err := o.clear(ctx); err != nil {
		return err
	}
	run, err := m.state.HostresRun(ctx, o.run)
	if err != nil || run.LeaseID != "" {
		return err
	}
	return pause(ctx, nil, syncInterval)
}

// rejected records a refusal received in history gen; one that arrives after the
// cursor has moved to another generation changes nothing.
func (m *Manager) rejected(ctx context.Context, o *outage, gen int) (Outcome, error) {
	release, err := m.own(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	cursor, err := m.cursor(ctx)
	if err != nil || cursor.HistoryGen != gen {
		return "", err
	}
	if err := m.state.RaiseAlert(ctx, contract.AlertKindBrokerContract, string(o.run)); err != nil {
		return "", err
	}
	return OutcomeRejected, nil
}

func (m *Manager) stopStep(
	ctx context.Context,
	o *outage,
	run Run,
	_ <-chan struct{},
) (Outcome, error) {
	switch {
	case run.LeaseID != "":
		return m.abandon(ctx, o, run)
	case run.RequestID == "":
		return OutcomeAbsent, nil
	case m.isHalted():
		return "", o.wait(ctx, errHalted)
	case !m.isReady():
		return "", o.wait(ctx, errNoSession)
	}
	gen, _, err := m.probe(ctx, run, true)
	if errors.Is(err, errAbsent) {
		cleared, err := m.clearIntent(ctx, run, gen)
		if err != nil || !cleared {
			return "", err
		}
		return OutcomeAbsent, nil
	}
	return m.settle(ctx, o, gen, err)
}

// abandon releases a recorded lease that its live session still holds.
func (m *Manager) abandon(ctx context.Context, o *outage, run Run) (Outcome, error) {
	if view := run.Lease; view != nil && !waiting(view.State) {
		if view.State == stateUnknown {
			return OutcomeAbsent, nil
		}
		return OutcomeTerminal, nil
	}
	switch {
	case m.isHalted():
		return "", o.wait(ctx, errHalted)
	case !m.isReady():
		return "", o.wait(ctx, errNoSession)
	}
	if !m.live(run.SessionID) {
		// hostres ends the leases of an ended session itself.
		return OutcomeTerminal, nil
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return "", err
	}
	err = m.release(ctx, run.SessionID, run.LeaseID)
	switch {
	case err == nil:
		return OutcomeReleased, nil
	case errors.Is(err, errStale):
		return "", pause(ctx, nil, syncInterval)
	case answered(err, wire.ErrorCodeSessionEnded):
		m.endSession(run.SessionID)
		return "", nil
	case answered(err, wire.ErrorCodeUnknownLease):
		// A recorded lease is missing: a broker history regression (INV-21).
		return "", m.halt(ctx)
	case endedOtherwise(err):
		return OutcomeTerminal, nil
	case definitive(err):
		return m.rejected(ctx, o, cursor.HistoryGen)
	default:
		return "", o.wait(ctx, err)
	}
}

// endedOtherwise reports a release refused because the lease is ending or ended
// for another reason: a tombstone, or a drain of its session.
func endedOtherwise(err error) bool {
	return answered(err, wire.ErrorCodeLeaseReleased) || answered(err, wire.ErrorCodeLeaseExpired) ||
		answered(err, wire.ErrorCodeLeaseCancelled) || answered(err, wire.ErrorCodeLeaseTimedOut) ||
		answered(err, wire.ErrorCodeLeaseRevoked) || answered(err, wire.ErrorCodeInvalidTransition)
}

func (m *Manager) release(ctx context.Context, sessionID, leaseID contract.UUID) error {
	admitted, secret, done, ok := m.hold(ctx, sessionID)
	if !ok {
		return errNoSecret
	}
	defer done()
	_, _, err := send[wire.ReleaseReceipt](admitted, m, request{
		method: http.MethodPost, path: "/v1/leases/" + string(leaseID) + "/release", secret: secret,
		body: map[string]any{"outcome": "abandoned"}, bodySchema: "release-request.schema.json",
		reply: "release-receipt.schema.json",
	})
	return cutOff(admitted, err)
}

// probe asks hostres once what became of a submit intent: while its session is
// current and submit allows, it replays the stored request; otherwise it
// looks the request up. A view is accepted and returned. gen is the
// history the question was asked in.
func (m *Manager) probe(
	ctx context.Context,
	run Run,
	submit bool,
) (gen int, got answer, err error) {
	if run.Job == nil {
		return 0, got, errors.New("hostres: run " + string(run.StageRunID) + " has no start_job")
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return 0, got, err
	}
	gen = cursor.HistoryGen
	admitted, secret, release, ok := m.hold(ctx, run.SessionID)
	if !ok {
		return gen, got, errNoSecret
	}
	defer release()
	submit = submit && m.live(run.SessionID)
	body, err := run.request()
	if err != nil {
		return gen, got, err
	}
	call := request{method: http.MethodPost, path: "/v1/leases", secret: secret,
		body: body, bodySchema: "lease-request.schema.json"}
	if !submit {
		call = request{method: http.MethodGet, path: "/v1/sessions/" + string(run.SessionID) + "/lease",
			query: url.Values{"request_id": {run.RequestID}}, secret: secret}
	}
	got, err = m.fetch(admitted, call)
	err = cutOff(admitted, err)
	switch {
	case submit && answered(err, wire.ErrorCodeSessionEnded):
		m.endSession(run.SessionID)
		return gen, got, errSessionEnded
	case !submit && answered(err, wire.ErrorCodeUnknownLease):
		return gen, got, errAbsent
	case err != nil && !submit:
		return gen, got, fmt.Errorf("%w: %w", errLookup, err)
	case err != nil:
		return gen, got, err
	case got.lease.SessionID != run.SessionID || got.requestID != run.RequestID:
		return gen, got, errors.New("hostres: hostres answered for another request")
	}
	return gen, got, m.accept(ctx, run, gen, got)
}

func (m *Manager) isReady() bool {
	select {
	case <-m.ready:
		return true
	default:
		return false
	}
}
