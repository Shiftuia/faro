package broker

import (
	"context"

	"github.com/Shiftuia/faro/contract"
)

// Run is what faro durably knows about one stage run's capacity.
type Run struct {
	ID      contract.UUID
	TaskID  contract.UUID
	TaskSeq contract.Seq
	State   contract.StageRunState
	// Ref is the adapter's reference, empty while the run has none.
	Ref contract.BrokerRef
	// Pending marks a request that may have reached the broker and is not answered
	// yet: until it clears, a run without an observation may hold a reservation.
	Pending bool
	// Capacity is the latest accepted observation, nil before the first one, and
	// Generation the broker history generation it was read in.
	Capacity   *Observation
	Generation int
	// RequestID is the id of the run's start command and Job what it carries;
	// both are empty for a run without one.
	RequestID     contract.UUID
	Job           *contract.Job
	StopRequested bool
	// Quiesced marks a run whose unit is durably recorded as quiet for good. A
	// stopping run gives its capacity back only then.
	Quiesced bool
}

// Unanswered reports a request that may have reached the broker with no answer
// recorded: the run may hold a reservation faro has no reference to.
func (r Run) Unanswered() bool { return r.Pending && r.Capacity == nil }

// Accepts reports whether the run may still request or be handed capacity.
func (r Run) Accepts() bool {
	live := r.State == contract.StageRunStateStarting || r.State == contract.StageRunStateRunning
	return live && !r.StopRequested
}

// Cursor is the durable resume point of one broker's event stream.
type Cursor struct {
	HostID     string
	InstanceID contract.UUID
	Seq        contract.Seq
	// Generation is the broker history generation the cursor was read in; it
	// stays 0 until the schema break (a detected regression halts the manager
	// instead of changing it).
	Generation int
}

// RetainedRef is one run's retained broker reference: the stage run id and its
// raw reference, carrying none of the task, outbox or capacity state a full
// Run joins in (ADR 0031).
type RetainedRef struct {
	StageRunID contract.UUID
	Ref        contract.BrokerRef
}

// Journal is the durable side of an adapter that follows its broker on its own,
// beside the calls of the Broker port. Faro's engine provides it. Every write
// runs in one writer transaction and hands the adapter the facts as they are
// then, so an answer to an outdated question changes nothing.
type Journal interface {
	BrokerCursor(ctx context.Context, hostID string) (Cursor, bool, error)
	// InitBrokerCursor creates the cursor row of a host seen for the first time,
	// seeded at seq so that frames at or before it are never later imported or
	// notified. An existing row is left exactly as it was.
	InitBrokerCursor(ctx context.Context, hostID string, instance contract.UUID, seq contract.Seq) error
	// AdvanceBrokerCursor moves the cursor from what the caller read to one event,
	// importing it when imported is not nil. It reports false, writing nothing,
	// when the cursor no longer matches.
	AdvanceBrokerCursor(
		ctx context.Context,
		from Cursor,
		instance contract.UUID,
		seq contract.Seq,
		imported *contract.BrokerEventRef,
	) (bool, error)

	BrokerRun(ctx context.Context, run contract.UUID) (Run, error)
	// OpenBrokerRuns are the runs with a reference that may still change.
	OpenBrokerRuns(ctx context.Context) ([]Run, error)
	// RetainedBrokerRuns are the ref-only records of every run with a reference
	// ever recorded, open or settled: unlike OpenBrokerRuns, a settled
	// run stays visible so a late-arriving event can still resolve its
	// ownership.
	RetainedBrokerRuns(ctx context.Context) ([]RetainedRef, error)
	// SetBrokerRef binds, moves or clears the reference of a run without an
	// accepted observation, in history generation of hostID. change returns the
	// new reference, empty to clear it, or false to leave it.
	SetBrokerRef(
		ctx context.Context,
		hostID string,
		generation int,
		run contract.UUID,
		change func(Run) (contract.BrokerRef, bool),
	) (bool, error)
	// ObserveCapacity records the observation report returns for the run, once per
	// key, if the history of hostID is still generation. report returns false when
	// what the adapter asked about is no longer the run's reservation.
	ObserveCapacity(
		ctx context.Context,
		hostID string,
		generation int,
		run contract.UUID,
		key contract.IdempotencyKey,
		report func(Run) (Observation, bool, error),
	) error
	// ConfirmCapacity runs publish while no write can change whether accepted
	// holds for the run, and reports whether publish ran and succeeded.
	ConfirmCapacity(
		ctx context.Context,
		run contract.UUID,
		accepted func(Run) bool,
		publish func() error,
	) (bool, error)
	// HoldOpenBrokerRuns runs use on the open runs inside a writer transaction, so
	// that no new run can come to depend on anything use gives up.
	HoldOpenBrokerRuns(ctx context.Context, use func([]Run) error) error

	RaiseAlert(ctx context.Context, kind contract.AlertKind, subject string) error
	ClearAlert(ctx context.Context, kind contract.AlertKind, subject string) error
}
