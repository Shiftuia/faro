// Package broker is Faro's port to a resource broker: request capacity for a
// stage run, observe it and release it. An adapter implements it for one broker
// and keeps everything specific to that broker behind the opaque reference.
package broker

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// Observation is one confirmed view of a run's reservation.
type Observation = contract.BrokerObservation

// Status says whether a run waits for, holds, lost or gave up its capacity.
type Status = contract.BrokerStatus

// Reason says why a reservation is no longer held.
type Reason = contract.BrokerReason

// Room is what a request for capacity made now would find free, after everything already queued.
type Room = contract.CapacityRow

// Request names the capacity one stage run needs.
type Request struct {
	RunID contract.UUID
	// RequestID is the id of the run's start command. With RunID it identifies
	// the request: a repeat returns the same reservation and never a second one.
	RequestID contract.UUID
	Capacity  contract.JobCapacity
}

// Launch is how the unit of a held run starts: the command line, with whatever
// wraps the payload to hold it to the reservation, and its environment.
type Launch struct {
	Argv []string
	Env  map[string]string
	// Slice is the resource group the unit is placed in, nil for none.
	Slice *string
	// MemoryMaxBytes is the grant's memory ceiling in bytes, nil for unlimited.
	MemoryMaxBytes *uint64
	// Exits says what an exit status of the unit means when the payload was never
	// entered: the failure the wrapper reports with it.
	Exits map[int]contract.FailureClass
}

// Launcher prepares the start of a held run's unit around the payload command.
// Before it returns, whatever the wrapper reads from the run directory is there.
// An error means there is nothing to start now, and the call is made again while
// the run still accepts a start.
type Launcher interface {
	Launch(ctx context.Context, run Run, payload []string) (Launch, error)
}

// ErrUnavailable marks an exchange with no confirmed answer: nothing is decided
// and the same call is made again later.
var ErrUnavailable = errors.New("broker: unavailable")

// ErrRefused marks the broker's definitive answer that the run's request can
// never succeed: the broker holds nothing under it and the call is not repeated.
// An adapter returns it only for a request it never reported a reservation for;
// whatever it did report ends through an observation.
var ErrRefused = errors.New("broker: request refused")

// Broker is the port. Every reply is a confirmed, current observation of the
// run's reservation, carrying the reference to use from then on; an answer the
// adapter cannot confirm is an error. Version grows with every change of one
// reservation. Faro hands a reference back as the bytes it received. Only a
// request under which nothing was ever held, and for which the adapter keeps no
// reference, is answered without one: ended and settled.
type Broker interface {
	// Request asks for capacity. It may be repeated after any error.
	Request(ctx context.Context, request Request) (Observation, error)
	// Observe reads the reservation ref names.
	Observe(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error)
	// Release gives the reservation up, held or still waiting.
	Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error)
	// Room reads what is free now, ErrUnavailable while that is unknown.
	Room(ctx context.Context) (Room, error)
}
