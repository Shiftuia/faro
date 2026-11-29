package leases

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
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

// ErrInterrupted ends a start whose run stopped accepting a grant.
var ErrInterrupted = errors.New("leases: the start was interrupted before a grant")

var (
	// errAbsent is hostres confirming that a request never landed in its session.
	errAbsent       = errors.New("leases: hostres has no lease for the request")
	errSessionEnded = errors.New("leases: the hostres session ended")
	errNoSession    = errors.New("leases: no usable hostres session")
	errNoSecret     = errors.New("leases: the session secret is not in the sessions file")
	errUnread       = errors.New("leases: the lease is not yet read in the current history")
)

// Handle carries a claimed start_job or stop_job through hostres. It retries an
// unreachable or ambiguous broker without bound, until ctx ends.
func (m *Manager) Handle(ctx context.Context, command contract.CommandRecord, _ int64) (Outcome, error) {
	if command.StageRunID == nil {
		return "", errors.New("leases: command " + string(command.ID) + " names no stage run")
	}
	o := &outage{m: m, run: *command.StageRunID}
	defer m.setWait(o.run, "")
	switch command.Kind {
	case contract.CommandKindStartJob:
		return m.drive(ctx, o, m.startStep)
	case contract.CommandKindStopJob:
		return m.drive(ctx, o, m.stopStep)
	case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		return "", errors.New("leases: not a lease command: " + string(command.Kind))
	default:
		return "", errors.New("leases: unknown command kind " + string(command.Kind))
	}
}

// step advances a command by at most one broker call from freshly read state. An
// empty outcome with no error asks for another step.
type step func(context.Context, *outage, contract.HostresRun, <-chan struct{}) (Outcome, error)

func (m *Manager) drive(ctx context.Context, o *outage, next step) (Outcome, error) {
	for {
		changed := m.changes()
		run, err := m.state.HostresRun(ctx, o.run)
		if err != nil {
			return "", err
		}
		outcome, err := next(ctx, o, run, changed)
		if err != nil {
			return "", err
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
	run contract.HostresRun,
	changed <-chan struct{},
) (Outcome, error) {
	switch {
	case ended(run.State):
		return "", ErrInterrupted
	case run.Lease != nil && !waiting(run.Lease.State):
		return OutcomeTerminal, nil
	case !accepts(run):
		return "", ErrInterrupted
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
	return m.settle(ctx, o, err)
}

// awaitGrant waits on a recorded lease, which only the watcher and the rescan
// read, and hands the worker its grant once that is confirmed. A grant that is
// only stored decides nothing.
func (m *Manager) awaitGrant(
	ctx context.Context,
	o *outage,
	run contract.HostresRun,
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
			m.setWait(o.run, contract.WaitKindHostresQueued)
		}
		return "", pause(ctx, changed, syncInterval)
	}
	if err := o.clear(ctx); err != nil {
		return "", err
	}
	// A cancel, a reset or a rotation may have committed during that writer turn.
	run, ref, confirmed, err := m.confirmedGrant(ctx, o.run)
	if err != nil || !confirmed {
		return "", err
	}
	if run.Job == nil {
		return "", errors.New("leases: run " + string(run.StageRunID) + " has no start_job")
	}
	if err := m.writeReference(string(run.Job.Paths.RunDir), ref); err != nil {
		return "", err
	}
	return OutcomeGranted, nil
}

// confirmedGrant reads the run afresh and reports whether its grant may be handed
// off now: this process read it in the current history, with no rescan due, the
// current session holds it, and the run still accepts it. It returns the run and
// the reference of the grant.
func (m *Manager) confirmedGrant(
	ctx context.Context,
	runID contract.UUID,
) (contract.HostresRun, contract.HostresLeaseRef, bool, error) {
	var none contract.HostresLeaseRef
	run, err := m.state.HostresRun(ctx, runID)
	if err != nil {
		return run, none, false, err
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return run, none, false, err
	}
	kept, read := m.grantOf(runID)
	if !read || !accepts(run) || run.Lease == nil || run.Lease.State != contract.HostresLeaseStateGranted ||
		cursor.RescanNeeded || kept.gen != cursor.HistoryGen || run.LeaseGen != cursor.HistoryGen ||
		kept.ref.LeaseID != run.LeaseID || kept.ref.SessionID != run.SessionID || !m.live(run.SessionID) {
		return run, none, false, nil
	}
	return run, kept.ref, true, nil
}

// bind persists (current session, request id) before anything is submitted.
func (m *Manager) bind(ctx context.Context, o *outage, run contract.HostresRun, gen int) error {
	if run.Job == nil {
		return errors.New("leases: run " + string(run.StageRunID) + " has no start_job")
	}
	current, ok := m.currentSession()
	if !ok || current.ID == run.SessionID {
		return o.wait(ctx, errNoSession)
	}
	_, release, ok := m.hold(current.ID)
	if !ok {
		return o.wait(ctx, errNoSecret)
	}
	defer release()
	_, err := m.state.SetHostresIntent(ctx, contract.HostresIntentChange{
		HostID: m.host, StageRunID: run.StageRunID, RequestID: string(run.Job.LeaseRequest.RequestID),
		From: run.SessionID, To: current.ID, HistoryGen: gen,
	})
	return err
}

func (m *Manager) clearIntent(ctx context.Context, run contract.HostresRun, gen int) (bool, error) {
	return m.state.SetHostresIntent(ctx, contract.HostresIntentChange{
		HostID: m.host, StageRunID: run.StageRunID, RequestID: run.RequestID, From: run.SessionID, HistoryGen: gen,
	})
}

// settle handles what a start and a stop share after probing an intent.
func (m *Manager) settle(ctx context.Context, o *outage, err error) (Outcome, error) {
	switch {
	case err == nil:
		return "", m.recorded(ctx, o)
	case errors.Is(err, errSessionEnded):
		return "", nil
	case definitive(err):
		// The intent stays: until the run records its outcome, it is what keeps a
		// restart from submitting the rejected request in another session.
		return m.rejected(ctx, o)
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

func (m *Manager) rejected(ctx context.Context, o *outage) (Outcome, error) {
	if err := m.state.RaiseAlert(ctx, contract.AlertKindHostresContract, string(o.run)); err != nil {
		return "", err
	}
	return OutcomeRejected, nil
}

func (m *Manager) stopStep(
	ctx context.Context,
	o *outage,
	run contract.HostresRun,
	_ <-chan struct{},
) (Outcome, error) {
	switch {
	case run.LeaseID != "":
		return m.abandon(ctx, o, run)
	case run.RequestID == "":
		return OutcomeAbsent, nil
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
	return m.settle(ctx, o, err)
}

// abandon releases a recorded lease that its live session still holds.
func (m *Manager) abandon(ctx context.Context, o *outage, run contract.HostresRun) (Outcome, error) {
	if view := run.Lease; view != nil && !waiting(view.State) {
		if view.State == contract.HostresLeaseStateUnknown {
			return OutcomeAbsent, nil
		}
		return OutcomeTerminal, nil
	}
	if !m.isReady() {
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
	if run.Lease == nil || run.LeaseGen != cursor.HistoryGen {
		// Only a lease read in the current history is released.
		return "", o.wait(ctx, errUnread)
	}
	err = m.release(ctx, run.SessionID, run.LeaseID)
	switch {
	case err == nil:
		return OutcomeReleased, nil
	case answered(err, contractv1.ErrorCodeSessionEnded):
		m.endSession(run.SessionID)
		return "", nil
	case answered(err, contractv1.ErrorCodeUnknownLease):
		// A recorded lease is missing: a history loss. What is left to release is
		// decided in the current history, not by this reply.
		if resetErr := m.reset(ctx, cursor.HistoryGen); resetErr != nil {
			return "", resetErr
		}
		return "", o.wait(ctx, err)
	case endedOtherwise(err):
		return OutcomeTerminal, nil
	case definitive(err):
		return m.rejected(ctx, o)
	default:
		return "", o.wait(ctx, err)
	}
}

// endedOtherwise reports a release refused because the lease is ending or ended
// for another reason: a tombstone, or a drain of its session.
func endedOtherwise(err error) bool {
	return answered(err, contractv1.ErrorCodeLeaseReleased) || answered(err, contractv1.ErrorCodeLeaseExpired) ||
		answered(err, contractv1.ErrorCodeLeaseCancelled) || answered(err, contractv1.ErrorCodeLeaseTimedOut) ||
		answered(err, contractv1.ErrorCodeLeaseRevoked) || answered(err, contractv1.ErrorCodeInvalidTransition)
}

func (m *Manager) release(ctx context.Context, sessionID, leaseID contract.UUID) error {
	secret, done, ok := m.hold(sessionID)
	if !ok {
		return errNoSecret
	}
	defer done()
	_, _, err := send[contractv1.ReleaseReceipt](ctx, m, request{
		method: http.MethodPost, path: "/v1/leases/" + string(leaseID) + "/release", secret: secret,
		body: map[string]any{"outcome": "abandoned"}, bodySchema: "release-request.schema.json",
		reply: "release-receipt.schema.json",
	})
	return err
}

// probe asks hostres once what became of a submit intent: while its session is
// current and submit allows, it replays the stored request (FR-10); otherwise it
// looks the request up (FR-27). A view is accepted and returned. gen is the
// history the question was asked in.
func (m *Manager) probe(
	ctx context.Context,
	run contract.HostresRun,
	submit bool,
) (gen int, got answer, err error) {
	if run.Job == nil {
		return 0, got, errors.New("leases: run " + string(run.StageRunID) + " has no start_job")
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return 0, got, err
	}
	gen = cursor.HistoryGen
	secret, release, ok := m.hold(run.SessionID)
	if !ok {
		return gen, got, errNoSecret
	}
	defer release()
	submit = submit && m.live(run.SessionID)
	call := request{method: http.MethodPost, path: "/v1/leases", secret: secret,
		body: run.Job.LeaseRequest, bodySchema: "lease-request.schema.json"}
	if !submit {
		call = request{method: http.MethodGet, path: "/v1/sessions/" + string(run.SessionID) + "/lease",
			query: url.Values{"request_id": {run.RequestID}}, secret: secret}
	}
	got, err = m.fetch(ctx, call)
	switch {
	case submit && answered(err, contractv1.ErrorCodeSessionEnded):
		m.endSession(run.SessionID)
		return gen, got, errSessionEnded
	case !submit && answered(err, contractv1.ErrorCodeUnknownLease):
		return gen, got, errAbsent
	case err != nil:
		return gen, got, err
	case got.lease.SessionID != run.SessionID || got.requestID != run.RequestID:
		return gen, got, errors.New("leases: hostres answered for another request")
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
