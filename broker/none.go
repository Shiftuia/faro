package broker

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// none is the unlimited local broker: every request is held at once.
type none struct {
	mu sync.Mutex
	// released remembers what this process gave up. After a restart an
	// unrecorded release reads as held again and is simply released again.
	released map[contract.UUID]bool
}

// NewNone returns a broker without limits, for a host where nothing arbitrates
// capacity.
func NewNone() Broker { return &none{released: map[contract.UUID]bool{}} }

func (n *none) Request(_ context.Context, request Request) (Observation, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.view(request.RunID), nil
}

func (n *none) Observe(_ context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error) {
	if !slices.Equal(ref, noneRef(run)) {
		return Observation{}, errors.New("broker: the reference is not of run " + string(run))
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.view(run), nil
}

func (n *none) Release(_ context.Context, run contract.UUID, ref contract.BrokerRef) (Observation, error) {
	if !slices.Equal(ref, noneRef(run)) {
		return Observation{}, errors.New("broker: the reference is not of run " + string(run))
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.released[run] = true
	return n.view(run), nil
}

// view is the reservation of a run; mu is held.
func (n *none) view(run contract.UUID) Observation {
	if n.released[run] {
		reason := contract.BrokerReasonReleased
		return Observation{
			Ref: noneRef(run), Status: contract.BrokerStatusEnded, Reason: &reason, Version: 2, Settled: true,
		}
	}
	return Observation{Ref: noneRef(run), Status: contract.BrokerStatusHeld, Version: 1}
}

// noneRef is a UUID quoted into an object, so it needs no escaping.
func noneRef(run contract.UUID) contract.BrokerRef {
	return contract.BrokerRef(`{"run":"` + string(run) + `"}`)
}
