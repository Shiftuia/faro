// Package landing is the merge queue: which waiting integrate runs form a repo's next batch, which batch proceeds,
// which member's run carries it and how a red check on a batch's tip splits it. A repo lands one batch at a time: its
// members ride the integrate and merged check stages together, one of them doing the work for all.
package landing

import (
	"cmp"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// DefaultBatchMax caps a batch of a repo whose config sets no landing_batch_max.
const DefaultBatchMax = 5

// Run is one active run that lands into Repo: a waiting or running integrate run, or any run of a batch.
type Run struct {
	ID     contract.UUID
	TaskID contract.UUID
	Repo   contract.Key
	// Batch is the batch the run belongs to, empty for none: the task id of the batch's first member.
	Batch      contract.UUID
	Kind       contract.StageKind
	Waiting    bool
	BackingOff bool // the run is a retry that waits out a time
	CreatedSeq contract.Seq
	EnqueueSeq contract.Seq // of the run's task
}

// Queue is one repo's landing queue.
type Queue struct {
	Repo contract.Key
	// Current is the batch in progress, its carrier first, and empty when there is none. While Forming, it is the
	// batch admitting its first run would make, and no run of it is marked yet.
	Current []Run
	Forming bool
	// Queued are the repo's other runs in the order they get their turn: the halves of a split batch first, then the
	// runs no batch holds, oldest first.
	Queued []Run
}

// BatchID is the batch Current is, or becomes when it forms.
func (q Queue) BatchID() contract.UUID {
	if q.Forming {
		return q.Current[0].TaskID
	}
	return q.Current[0].Batch
}

// Plan is the landing queue of every repo that has a run, ordered by repo. batchMax is a repo's configured cap, zero
// for the default.
func Plan(runs []Run, batchMax func(contract.Key) int) []Queue {
	byRepo := map[contract.Key][]Run{}
	for _, r := range runs {
		byRepo[r.Repo] = append(byRepo[r.Repo], r)
	}
	out := make([]Queue, 0, len(byRepo))
	for repo, members := range byRepo {
		limit := batchMax(repo)
		if limit <= 0 {
			limit = DefaultBatchMax
		}
		out = append(out, plan(repo, members, limit))
	}
	slices.SortFunc(out, func(a, b Queue) int { return cmp.Compare(a.Repo, b.Repo) })
	return out
}

func plan(repo contract.Key, runs []Run, limit int) Queue {
	q := Queue{Repo: repo}
	batches := map[contract.UUID][]Run{}
	var ready []Run
	landing := false
	for _, r := range runs {
		switch {
		case r.Batch != "":
			batches[r.Batch] = append(batches[r.Batch], r)
		case r.Waiting:
			ready = append(ready, r)
		default:
			// A run landing outside any batch still holds the repo.
			landing = true
		}
	}
	// Readiness decides, never priority.
	slices.SortFunc(ready, byAge)
	ordered := make([][]Run, 0, len(batches))
	for _, members := range batches {
		slices.SortFunc(members, byCarrier)
		ordered = append(ordered, members)
	}
	// A batch at work goes first; among waiting ones the order holds while their runs move between stages, which
	// their tasks' queue positions do and their runs' own age does not.
	slices.SortFunc(ordered, func(a, b []Run) int {
		return cmp.Or(compareBool(a[0].Waiting, b[0].Waiting), cmp.Compare(oldestTask(a), oldestTask(b)),
			cmp.Compare(a[0].Batch, b[0].Batch))
	})
	switch {
	case len(ordered) > 0:
		q.Current = ordered[0]
		for _, members := range ordered[1:] {
			q.Queued = append(q.Queued, members...)
		}
	case !landing && len(ready) > 0:
		n := min(limit, len(ready))
		q.Current, q.Forming, ready = ready[:n:n], true, ready[n:]
	}
	q.Queued = append(q.Queued, ready...)
	return q
}

func byAge(a, b Run) int {
	return cmp.Or(cmp.Compare(a.CreatedSeq, b.CreatedSeq), cmp.Compare(a.ID, b.ID))
}

// byCarrier puts a batch's carrier first: the run already admitted, else a retry waiting out its backoff, which is
// the batch's backoff, else the member of the oldest task, which stays the same from one retry to the next.
func byCarrier(a, b Run) int {
	return cmp.Or(compareBool(a.Waiting, b.Waiting), compareBool(!a.BackingOff, !b.BackingOff),
		cmp.Compare(a.EnqueueSeq, b.EnqueueSeq), byAge(a, b))
}

func oldestTask(members []Run) contract.Seq {
	seq := members[0].EnqueueSeq
	for _, m := range members[1:] {
		seq = min(seq, m.EnqueueSeq)
	}
	return seq
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}

// Split places the task taskID after the check of a batch's tip went red. tip are the tasks whose changes that tip
// held, in fold order. ok reports a shared tip, one of more than one task: the verdict names nobody, so the batch is
// split in two, the first half rounded up, and half is the batch the task goes on in. Every member computes it from
// the same list.
func Split(tip []contract.UUID, taskID contract.UUID) (half contract.UUID, ok bool) {
	i := slices.Index(tip, taskID)
	if len(tip) < 2 || i < 0 {
		return "", false
	}
	if first := (len(tip) + 1) / 2; i >= first {
		return tip[first], true
	}
	return tip[0], true
}
