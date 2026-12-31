package broker

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// local is an unlimited in-process broker: every request is held at once.
type local struct {
	// member names the one member of its references, so that a local broker never
	// takes another's reference for its own.
	member string
	mu     sync.Mutex
	// released remembers what this process gave up. After a restart an
	// unrecorded release reads as held again and is simply released again.
	released map[contract.UUID]bool
}

// NewNone returns a broker without limits, for a host where nothing arbitrates
// capacity.
func NewNone() Broker { return newLocal("run") }

// NewFake returns a second unlimited broker with references of its own. Tests
// select it to tell the configured broker from the unlimited one.
func NewFake() Broker { return newLocal("fake_run") }

func newLocal(member string) *local {
	return &local{member: member, released: map[contract.UUID]bool{}}
}

// Local returns the in-process broker a configured selection names. It is nil for
// a broker outside the process, whose adapter the composition root wires, and for
// a selection it does not know.
func Local(kind contract.ConfigBroker) Broker {
	switch kind {
	case contract.ConfigBrokerNone:
		return NewNone()
	case contract.ConfigBrokerFake:
		return NewFake()
	case contract.ConfigBrokerHostres:
		return nil
	default:
		return nil
	}
}

func (l *local) Request(_ context.Context, request Request) (Observation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.view(request.RunID), nil
}

func (l *local) Observe(_ context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error) {
	if err := l.own(run, ref); err != nil {
		return Observation{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.view(run), nil
}

func (l *local) Release(_ context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error) {
	if err := l.own(run, ref); err != nil {
		return Observation{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.released[run] = true
	return l.view(run), nil
}

// Room has room for anything: nothing limits an unlimited broker.
func (l *local) Room(context.Context) (Room, error) {
	return Room{CPUTokens: math.MaxInt32, MemMiB: math.MaxInt32}, nil
}

// Launch runs the payload as it is: nothing enforces an unlimited reservation.
func (l *local) Launch(_ context.Context, _ Run, payload []string) (Launch, error) {
	return Launch{Argv: slices.Clone(payload)}, nil
}

// own fails closed on a reference this broker did not issue for the run.
func (l *local) own(run contract.UUID, ref contract.BrokerRef) error {
	if !slices.Equal(ref, l.ref(run)) {
		return errors.New("broker: the reference is not of run " + string(run))
	}
	return nil
}

// view is the reservation of a run; mu is held.
func (l *local) view(run contract.UUID) Observation {
	if l.released[run] {
		reason := contract.BrokerReasonReleased
		return Observation{
			Ref: l.ref(run), Status: contract.BrokerStatusEnded, Reason: &reason, Version: 2, Settled: true,
		}
	}
	return Observation{Ref: l.ref(run), Status: contract.BrokerStatusHeld, Version: 1}
}

// ref is a UUID quoted into an object, so it needs no escaping.
func (l *local) ref(run contract.UUID) contract.BrokerRef {
	return contract.BrokerRef(`{"` + l.member + `":"` + string(run) + `"}`)
}
