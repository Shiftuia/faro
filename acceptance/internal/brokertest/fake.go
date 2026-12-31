// Package brokertest supplies independent brokers for acceptance tests.
package brokertest

import (
	"context"
	"fmt"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// Fake uses a run ID as its only lookup key. Its opaque references contain
// no session, process, numeric token, or identifier understood by Faro.
type Fake struct {
	initial        broker.Status
	LoseFirstReply bool
	RequestCalls   int
	Requests       map[contract.UUID]broker.Request
	Views          map[contract.UUID]broker.Observation
	Releases       map[contract.UUID]int
	// Free is what a request made now would find, room for anything until a test limits it; RoomErr replaces it.
	Free    contract.CapacityRow
	RoomErr error
}

var _ broker.Broker = (*Fake)(nil)

func NewFake(status broker.Status) *Fake {
	return &Fake{
		initial:  status,
		Requests: make(map[contract.UUID]broker.Request),
		Views:    make(map[contract.UUID]broker.Observation),
		Releases: make(map[contract.UUID]int),
		Free:     contract.CapacityRow{CPUTokens: 1 << 20, MemMiB: 1 << 30},
	}
}

func (b *Fake) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	b.RequestCalls++
	if before, ok := b.Requests[req.RunID]; ok {
		if before != req {
			return broker.Observation{}, fmt.Errorf("capacity request changed on replay: %+v != %+v", req, before)
		}
		return b.Observe(ctx, req.RunID, b.Views[req.RunID].Ref)
	}
	b.Requests[req.RunID] = req
	b.Views[req.RunID] = broker.Observation{
		Status: b.initial, Version: 1,
		Ref: contract.BrokerRef(fmt.Sprintf(`{"reservation":["ticket-%d",false,{"priority":"regular"}]}`, len(b.Requests))),
	}
	if b.LoseFirstReply {
		b.LoseFirstReply = false
		return broker.Observation{}, broker.ErrUnavailable
	}
	return b.Observe(ctx, req.RunID, b.Views[req.RunID].Ref)
}

func (b *Fake) Observe(_ context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	view, ok := b.Views[run]
	if !ok || string(ref) != string(view.Ref) {
		return broker.Observation{}, fmt.Errorf("unexpected capacity reference for %s: %s", run, ref)
	}
	return view, nil
}

func (b *Fake) Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	view, err := b.Observe(ctx, run, ref)
	if err != nil {
		return broker.Observation{}, err
	}
	b.Releases[run]++
	if view.Status != "ended" {
		b.Transition(run, "ended", "released")
	}
	return b.Views[run], nil
}

// Room answers the host's free capacity, or the outage a test set.
func (b *Fake) Room(context.Context) (contract.CapacityRow, error) { return b.Free, b.RoomErr }

func (b *Fake) Transition(run contract.UUID, status broker.Status, reason broker.Reason) {
	view := b.Views[run]
	view.Status, view.Version = status, view.Version+1
	view.Reason = nil
	if reason != "" {
		view.Reason = &reason
	}
	view.Settled = status == "ended"
	b.Views[run] = view
}
