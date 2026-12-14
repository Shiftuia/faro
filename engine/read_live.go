package engine

import (
	"context"
	"encoding/json"

	"github.com/Shiftuia/faro/contract"
)

// BrokerSample is the live wait an adapter reports for one reservation of one
// run. Faro keeps it opaque and passes it through.
type BrokerSample struct {
	Run  contract.UUID
	Ref  contract.BrokerRef
	Wait map[string]any
}

// WaitSampler answers the adapter's current sample of a run, if it has one.
type WaitSampler func(ctx context.Context, run contract.UUID) (BrokerSample, bool)

// liveWaits returns a run's waits with the adapter's sample attached to a
// broker wait, and only while that sample names this run and the reservation the
// run holds now. A stored wait duration is never a sample.
func (w *writer) liveWaits(ctx context.Context, waits []contract.Wait, run contract.StageRunRecord) []contract.Wait {
	out := append([]contract.Wait{}, waits...)
	if w.live.Sample == nil || run.Capacity == nil {
		return out
	}
	for i := range out {
		if out[i].Kind != contract.WaitKindBrokerWaiting {
			continue
		}
		sample, ok := w.live.Sample(ctx, run.ID)
		if !ok || sample.Run != run.ID || sample.Wait == nil || len(sample.Ref) == 0 {
			continue
		}
		// canonicalRef reads the first JSON value only. A sample's reference comes
		// from outside the database, so the whole of it must be that one value.
		if !json.Valid(sample.Ref) {
			continue
		}
		have, errSample := canonicalRef(sample.Ref)
		want, errRun := canonicalRef(run.Capacity.Ref)
		if errSample != nil || errRun != nil || have != want {
			continue
		}
		live := contract.WaitBroker(sample.Wait)
		out[i].Broker = &live
	}
	return out
}
