package queue

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/landing"
)

// Landings is every repo's landing queue as the snapshot's runs make it: what the scheduler admits from and what the
// queue reads show.
func Landings(s Snapshot) []landing.Queue {
	var runs []landing.Run
	for id, r := range s.Runs {
		if r.Kind != contract.StageKindIntegrate && r.Batch == "" {
			continue
		}
		runs = append(runs, landing.Run{
			ID: id, TaskID: r.Task.ID, Repo: r.landingRepo(), Batch: r.Batch, Kind: r.Kind,
			Waiting:    r.State == contract.ActiveStageRunStateWaiting,
			BackingOff: r.RetryAfter != nil,
			CreatedSeq: r.CreatedSeq, EnqueueSeq: r.Task.EnqueueSeq,
		})
	}
	return landing.Plan(runs, func(repo contract.Key) int {
		for _, row := range s.Config.Repos {
			if row.ID == repo {
				return row.LandingBatchMax
			}
		}
		return 0
	})
}

func (r Run) landingRepo() contract.Key {
	if r.LandingRepo != "" {
		return r.LandingRepo
	}
	return r.RepoID
}

// landingTurns is what the landing queues decide for the waiting runs: held says what each run that is no carrier
// waits on, and admits gives a waiting integrate carrier the batch its admission names.
func landingTurns(s Snapshot) (held WaitMap, admits map[contract.UUID]*contract.LandingBatch) {
	held, admits = WaitMap{}, map[contract.UUID]*contract.LandingBatch{}
	for _, q := range Landings(s) {
		if len(q.Current) > 0 {
			carrier := q.Current[0]
			batch := &contract.LandingBatch{ID: q.BatchID(), Runs: []contract.UUID{}}
			for _, m := range q.Current {
				if m.Kind == carrier.Kind && m.Waiting {
					batch.Runs = append(batch.Runs, m.ID)
				}
			}
			if carrier.Waiting && carrier.Kind == contract.StageKindIntegrate {
				admits[carrier.ID] = batch
			}
			for _, m := range q.Current[1:] {
				if m.Waiting {
					held[m.ID] = []contract.Wait{{Kind: contract.WaitKindLanding, Holders: []contract.UUID{carrier.ID}}}
				}
			}
		}
		position := 0
		for _, m := range q.Queued {
			if m.Waiting {
				position++
				held[m.ID] = []contract.Wait{{Kind: contract.WaitKindLanding, Position: ptr(position), Holders: []contract.UUID{}}}
			}
		}
	}
	return held, admits
}
