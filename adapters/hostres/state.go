package hostres

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// State is the durable side of the adapter in its own terms. Every write runs in
// one writer transaction and compares what the caller observed before it talked
// to hostres, so a stale answer changes nothing.
type State interface {
	HostresCursor(ctx context.Context, hostID string) (Cursor, bool, error)
	HostresRun(ctx context.Context, runID contract.UUID) (Run, error)
	HostresRunByLease(ctx context.Context, leaseID contract.UUID) (Run, bool, error)
	// HostresRunRetained resolves the run that recorded leaseID as its lease,
	// among every reference retained in history generation gen, open or settled
	// (ADR 0031): it finds a lease's own event regardless of whether the lease
	// is still watched, independent of OpenHostresRuns and the session release
	// scan.
	HostresRunRetained(ctx context.Context, gen int, leaseID contract.UUID) (Run, bool, error)
	// OpenHostresRuns are the runs whose recorded lease is still watched.
	OpenHostresRuns(ctx context.Context) ([]Run, error)

	// InitHostresCursor creates the cursor row of a host seen for the first
	// time, seeded at seq so that its past frames are never imported or
	// notified. An existing row is left exactly as it was.
	InitHostresCursor(ctx context.Context, hostID string, instance contract.UUID, seq contract.Seq) error
	SetHostresIntent(ctx context.Context, change IntentChange) (bool, error)
	// ObserveHostresLease records one view read in history generation gen.
	ObserveHostresLease(ctx context.Context, hostID string, runID contract.UUID, gen int, observed Observed) error
	AdvanceHostresCursor(
		ctx context.Context,
		from Cursor,
		instance contract.UUID,
		seq contract.Seq,
		imported *contract.BrokerEventRef,
	) (bool, error)
	// ResetHostresHistory loses every lease and intent of history observedGen and
	// starts the next one.
	ResetHostresHistory(ctx context.Context, hostID string, observedGen int) error
	// HandOffHostresGrant runs publish while no write can change whether the run
	// accepts this grant, and reports whether it did.
	HandOffHostresGrant(
		ctx context.Context,
		runID, leaseID, sessionID contract.UUID,
		publish func() error,
	) (bool, error)
	RetireHostresSessions(ctx context.Context, sessions []contract.UUID, retire func([]contract.UUID) error) error
	RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error
	ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error
}

// StateFor presents faro's broker journal, which the engine provides, in hostres
// terms: this adapter alone writes and reads what is inside a broker reference.
func StateFor(journal broker.Journal) State { return journalState{journal} }

type journalState struct{ broker.Journal }

func (s journalState) HostresCursor(ctx context.Context, hostID string) (Cursor, bool, error) {
	c, found, err := s.BrokerCursor(ctx, hostID)
	return Cursor{HostID: c.HostID, InstanceID: c.InstanceID, Seq: c.Seq, HistoryGen: c.Generation}, found, err
}

func (s journalState) InitHostresCursor(ctx context.Context, hostID string, instance contract.UUID, seq contract.Seq) error {
	return s.InitBrokerCursor(ctx, hostID, instance, seq)
}

func (s journalState) AdvanceHostresCursor(
	ctx context.Context,
	from Cursor,
	instance contract.UUID,
	seq contract.Seq,
	imported *contract.BrokerEventRef,
) (bool, error) {
	return s.AdvanceBrokerCursor(ctx, broker.Cursor{
		HostID: from.HostID, InstanceID: from.InstanceID, Seq: from.Seq, Generation: from.HistoryGen,
	}, instance, seq, imported)
}

func (s journalState) HostresRun(ctx context.Context, runID contract.UUID) (Run, error) {
	run, err := s.BrokerRun(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	return fromBroker(run)
}

// openRuns reads every open reference.
func (s journalState) openRuns(ctx context.Context) ([]Run, error) {
	open, err := s.OpenBrokerRuns(ctx)
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(open))
	for _, one := range open {
		run, err := fromBroker(one)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func (s journalState) HostresRunByLease(ctx context.Context, leaseID contract.UUID) (Run, bool, error) {
	runs, err := s.openRuns(ctx)
	if err != nil {
		return Run{}, false, err
	}
	// The newest run that recorded the lease.
	for _, run := range slices.Backward(runs) {
		if run.LeaseID == leaseID {
			return run, true, nil
		}
	}
	return Run{}, false, nil
}

func (s journalState) HostresRunRetained(ctx context.Context, gen int, leaseID contract.UUID) (Run, bool, error) {
	retained, err := s.RetainedBrokerRuns(ctx, gen)
	if err != nil {
		return Run{}, false, err
	}
	// The newest run that recorded the lease. Resolved from the retained
	// reference alone (ADR 0031): no start_job or capacity state is decoded.
	for _, raw := range slices.Backward(retained) {
		kept, err := parseReference(raw.Ref)
		if err != nil {
			return Run{}, false, err
		}
		if kept.LeaseID != leaseID {
			continue
		}
		return Run{
			StageRunID: raw.StageRunID, SessionID: kept.SessionID, RequestID: kept.RequestID,
			LeaseID: kept.LeaseID, Lease: kept.View, LeaseGen: gen, ref: raw.Ref,
		}, true, nil
	}
	return Run{}, false, nil
}

func (s journalState) OpenHostresRuns(ctx context.Context) ([]Run, error) {
	runs, err := s.openRuns(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(runs, func(run Run) bool { return run.LeaseID == "" || !watched(run.Lease) }), nil
}

func (s journalState) SetHostresIntent(ctx context.Context, change IntentChange) (bool, error) {
	var failure error
	changed, err := s.SetBrokerRef(ctx, change.HostID, change.HistoryGen, change.StageRunID,
		func(current broker.Run) (contract.BrokerRef, bool) {
			kept, err := parseReference(current.Ref)
			if err != nil {
				failure = err
				return nil, false
			}
			held := kept.SessionID == change.From && (change.From == "" || kept.RequestID == change.RequestID)
			if kept.LeaseID != "" || !held || (change.To != "" && !current.Accepts()) {
				return nil, false
			}
			if change.To == "" {
				return nil, true
			}
			next := reference{RequestID: change.RequestID, SessionID: change.To, Request: kept.Request}
			if next.Request == nil {
				if next.Request, err = leaseRequest(current, change.RequestID); err != nil {
					failure = err
					return nil, false
				}
			}
			ref, err := next.encode()
			if err != nil {
				failure = err
				return nil, false
			}
			return ref, true
		})
	return changed, errors.Join(failure, err)
}

func (s journalState) ObserveHostresLease(
	ctx context.Context,
	hostID string,
	runID contract.UUID,
	gen int,
	observed Observed,
) error {
	view := observed.Lease
	key := viewKey(gen, view)
	return s.ObserveCapacity(ctx, hostID, gen, runID, key,
		func(current broker.Run) (broker.Observation, bool, error) {
			kept, err := parseReference(current.Ref)
			if err != nil {
				return broker.Observation{}, false, err
			}
			// A view of another lease or session than the run holds or awaits is
			// no longer about this run.
			if (kept.LeaseID != "" && kept.LeaseID != view.LeaseID) ||
				(kept.SessionID != "" && kept.SessionID != view.SessionID) {
				return broker.Observation{}, false, nil
			}
			kept.SessionID, kept.LeaseID, kept.View = view.SessionID, view.LeaseID, &view
			if kept.RequestID == "" {
				kept.RequestID = string(current.RequestID)
			}
			if observed.Seq != 0 {
				kept.Seq = observed.Seq
			}
			if observed.Slice != nil {
				kept.Slice = observed.Slice
			}
			ref, err := kept.encode()
			if err != nil {
				return broker.Observation{}, false, err
			}
			return observation(ref, view), true, nil
		})
}

// viewKey records each revision of a lease once in a history.
func viewKey(gen int, view LeaseView) contract.IdempotencyKey {
	revision := strconv.Itoa(view.Rev)
	if view.State == stateUnknown {
		revision = "not_found"
	}
	return contract.IdempotencyKey("capacity:" + strconv.Itoa(gen) + ":" + string(view.LeaseID) + ":" + revision)
}

// ResetHostresHistory applies the rollback rule: every lease and intent of the
// ended history is lost. A recorded lease is reported lost through the port, its
// state unknown; an intent with no lease is abandoned.
func (s journalState) ResetHostresHistory(ctx context.Context, hostID string, observedGen int) error {
	return s.ResetBrokerHistory(ctx, hostID, observedGen,
		func(current broker.Run) (broker.Loss, bool, error) {
			kept, err := parseReference(current.Ref)
			if err != nil || !kept.needed() {
				return broker.Loss{}, false, err
			}
			if kept.LeaseID == "" {
				return broker.Loss{}, true, nil
			}
			lost := LeaseView{LeaseID: kept.LeaseID, SessionID: kept.SessionID, WaitMsByReason: map[string]int{}}
			if kept.View != nil {
				lost = *kept.View
			}
			lost.State = stateUnknown
			kept.View = &lost
			ref, err := kept.encode()
			if err != nil {
				return broker.Loss{}, false, err
			}
			report := observation(ref, lost)
			// Nothing of the old history is read again.
			report.Settled = true
			return broker.Loss{Report: &report, Key: viewKey(observedGen+1, lost)}, true, nil
		})
}

func (s journalState) HandOffHostresGrant(
	ctx context.Context,
	runID, leaseID, sessionID contract.UUID,
	publish func() error,
) (bool, error) {
	var failure error
	handed, err := s.ConfirmCapacity(ctx, runID, func(current broker.Run) bool {
		kept, err := parseReference(current.Ref)
		if err != nil {
			failure = err
			return false
		}
		return current.Accepts() && kept.View != nil && kept.View.State == wire.LeaseStateGranted &&
			kept.LeaseID == leaseID && kept.SessionID == sessionID
	}, publish)
	return handed, errors.Join(failure, err)
}

func (s journalState) RetireHostresSessions(
	ctx context.Context,
	sessions []contract.UUID,
	retire func([]contract.UUID) error,
) error {
	return s.HoldOpenBrokerRuns(ctx, func(open []broker.Run) error {
		used := map[contract.UUID]bool{}
		for _, run := range open {
			kept, err := parseReference(run.Ref)
			if err != nil {
				return err
			}
			if kept.needed() {
				used[kept.SessionID] = true
			}
		}
		free := slices.DeleteFunc(slices.Clone(sessions), func(id contract.UUID) bool { return used[id] })
		if len(free) == 0 {
			return nil
		}
		return retire(free)
	})
}
