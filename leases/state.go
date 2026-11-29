package leases

import (
	"context"

	"github.com/Shiftuia/faro/contract"
)

// State is the durable side of leases, satisfied by the engine. Every write runs
// in one writer transaction and compares what the caller observed before it
// talked to hostres, so a stale answer changes nothing (D-113).
type State interface {
	HostresCursor(ctx context.Context, hostID string) (contract.HostresCursor, bool, error)
	HostresRun(ctx context.Context, runID contract.UUID) (contract.HostresRun, error)
	HostresRunByLease(ctx context.Context, leaseID contract.UUID) (contract.HostresRun, bool, error)
	// OpenHostresRuns are the runs whose recorded lease is not terminal.
	OpenHostresRuns(ctx context.Context) ([]contract.HostresRun, error)
	// UnresolvedHostresRuns hold a submit intent with no recorded lease.
	UnresolvedHostresRuns(ctx context.Context) ([]contract.HostresRun, error)

	InitHostresCursor(ctx context.Context, hostID string, instance contract.UUID) error
	SetHostresIntent(ctx context.Context, change contract.HostresIntentChange) (bool, error)
	ObserveHostresLease(
		ctx context.Context,
		hostID string,
		runID contract.UUID,
		observed contract.EventPayloadStageRunLeaseObserved,
	) error
	AdvanceHostresCursor(
		ctx context.Context,
		from contract.HostresCursor,
		instance contract.UUID,
		seq contract.Seq,
		imported *contract.HostresEventRef,
	) (bool, error)
	ResetHostresHistory(ctx context.Context, hostID string, observedGen int) error
	CompleteHostresRescan(ctx context.Context, hostID string, gen int) error
	RetireHostresSessions(ctx context.Context, sessions []contract.UUID, retire func([]contract.UUID) error) error
	RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error
	ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error
}
