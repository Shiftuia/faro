package queue

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

// Need is the whole capacity a run takes: its stage's capacity row.
type Need struct{ CPUTokens, MemMiB int }

// NodeLoad is one configured node as placement sees it: its totals, what the checks faro holds there use, and
// whether the node's health lets it take a check now.
type NodeLoad struct {
	ID                contract.Key
	CPUTokens, MemMiB int
	UsedCPU, UsedMem  int
	Placeable         bool
}

// eligible reports a node that could take the need once it has room: placeable, and its totals hold the whole need.
func (n NodeLoad) eligible(need Need) bool {
	return n.Placeable && need.CPUTokens <= n.CPUTokens && need.MemMiB <= n.MemMiB
}

func (n NodeLoad) fits(need Need) bool {
	return n.eligible(need) && n.UsedCPU+need.CPUTokens <= n.CPUTokens && n.UsedMem+need.MemMiB <= n.MemMiB
}

// Place is the one rule that decides where a check runs: the first node, in config order, that fits the whole
// need; else, while some node could take it once it frees, the host if it has capacity free now, else nowhere yet
// (ok false) and the check waits for whichever frees first. With no node that could ever take it, the check
// is placed nowhere (an empty where): it waits for the host in the broker, without bound. A later filter or
// stage joins here, not in the queue's branches.
func Place(need Need, nodes []NodeLoad, hostBusy bool) (where contract.Key, ok bool) {
	anyEligible := false
	for _, n := range nodes {
		if n.fits(need) {
			return n.ID, true
		}
		anyEligible = anyEligible || n.eligible(need)
	}
	if !anyEligible {
		return "", true
	}
	return node.Host, !hostBusy
}

// checkPlacer places the waiting checks of one evaluation, charging each placement on a node to it so the next
// check of the pass sees what is left.
type checkPlacer struct {
	nodes    []NodeLoad
	hostBusy bool
	// holders are the check runs holding node or host capacity, in creation order.
	holders []contract.UUID
}

func newCheckPlacer(s Snapshot, runs []indexedRun) *checkPlacer {
	p := &checkPlacer{hostBusy: s.HostBusy}
	placeable := make(map[contract.Key]bool, len(s.PlaceableNodes))
	for _, id := range s.PlaceableNodes {
		placeable[id] = true
	}
	index := make(map[contract.Key]int, len(s.Config.Nodes))
	for i, n := range s.Config.Nodes {
		index[n.ID] = i
		p.nodes = append(p.nodes, NodeLoad{ID: n.ID, CPUTokens: n.CPUTokens, MemMiB: n.MemMiB, Placeable: placeable[n.ID]})
	}
	for _, r := range runs {
		if r.run.Kind != contract.StageKindCheck || r.run.State == contract.ActiveStageRunStateWaiting {
			continue
		}
		p.holders = append(p.holders, r.id)
		if i, ok := index[r.run.Placement]; ok {
			p.nodes[i].UsedCPU += r.run.Need.CPUTokens
			p.nodes[i].UsedMem += r.run.Need.MemMiB
		}
	}
	return p
}

// place decides one waiting check and charges a node placement.
func (p *checkPlacer) place(need Need) (contract.Key, bool) {
	where, ok := Place(need, p.nodes, p.hostBusy)
	for i := range p.nodes {
		if ok && p.nodes[i].ID == where {
			p.nodes[i].UsedCPU += need.CPUTokens
			p.nodes[i].UsedMem += need.MemMiB
		}
	}
	return where, ok
}

func (p *checkPlacer) wait() contract.Wait {
	return contract.Wait{Kind: contract.WaitKindCheckCapacity, Holders: nonNilClone(p.holders)}
}
