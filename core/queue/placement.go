package queue

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

// Need is the whole capacity a run takes: its stage's capacity row.
type Need struct{ CPUTokens, MemMiB int }

func (n Need) less(used Need) Need { return Need{n.CPUTokens - used.CPUTokens, n.MemMiB - used.MemMiB} }

// Executor is a place that can take a check now, the host or a node, with what is free there.
type Executor struct {
	ID   contract.Key
	Free Need
}

// Place is the one rule that decides where a check runs: the first executor, in preference order, with room for its
// whole need; else nowhere (an empty where), and the check waits in faro, holding and asking for nothing, until a
// later pass finds room. A later filter joins here, not in the queue's branches.
func Place(need Need, executors []Executor) contract.Key {
	for _, e := range executors {
		if need.CPUTokens <= e.Free.CPUTokens && need.MemMiB <= e.Free.MemMiB {
			return e.ID
		}
	}
	return ""
}

// checkPlacer places the waiting checks of one evaluation, charging each placement to its executor so the next
// check of the pass sees what is left.
type checkPlacer struct {
	executors []Executor
	// hostUnknown says nobody knows the host's room; holders are the check runs that are not waiting, in creation order.
	hostUnknown bool
	holders     []contract.UUID
}

// newCheckPlacer reads the executors of s: a node's room is its totals less the checks faro holds there, the host's
// is what its broker says is free. That answer cannot show a check the broker has not answered for yet, so the host
// takes no other check until it has.
func newCheckPlacer(s Snapshot, runs []indexedRun) *checkPlacer {
	nodes := make(map[contract.Key]Need, len(s.Config.Nodes))
	for _, n := range s.Config.Nodes {
		nodes[n.ID] = Need{CPUTokens: n.CPUTokens, MemMiB: n.MemMiB}
	}
	p := &checkPlacer{hostUnknown: s.HostRoom == nil}
	unanswered := false
	for _, r := range runs {
		if r.run.Kind != contract.StageKindCheck || r.run.State == contract.ActiveStageRunStateWaiting {
			continue
		}
		p.holders = append(p.holders, r.id)
		if free, onNode := nodes[r.run.Placement]; onNode {
			nodes[r.run.Placement] = free.less(r.run.Need)
		} else if r.run.State == contract.ActiveStageRunStateStarting && r.run.Capacity == nil {
			unanswered = true
		}
	}
	for _, id := range node.Executors(s.Config) {
		switch {
		case id == node.Host:
			if s.HostRoom != nil && !unanswered {
				p.executors = append(p.executors, Executor{ID: id, Free: Need{s.HostRoom.CPUTokens, s.HostRoom.MemMiB}})
			}
		case slices.Contains(s.PlaceableNodes, id):
			p.executors = append(p.executors, Executor{ID: id, Free: nodes[id]})
		}
	}
	return p
}

// place decides one waiting check and charges its executor. The host takes one check at a time until its broker has
// answered for it.
func (p *checkPlacer) place(need Need) contract.Key {
	where := Place(need, p.executors)
	i := slices.IndexFunc(p.executors, func(e Executor) bool { return e.ID == where })
	switch {
	case i < 0:
	case where == node.Host:
		p.executors = slices.Delete(p.executors, i, i+1)
	default:
		p.executors[i].Free = p.executors[i].Free.less(need)
	}
	return where
}

// wait is why a check stays in faro: no executor has room for it, or nobody knows the host's.
func (p *checkPlacer) wait() contract.Wait {
	if p.hostUnknown {
		return contract.Wait{Kind: contract.WaitKindBrokerUnavailable, Holders: []contract.UUID{}}
	}
	return contract.Wait{Kind: contract.WaitKindCheckCapacity, Holders: nonNilClone(p.holders)}
}
