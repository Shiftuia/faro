package queue

import (
	"github.com/Shiftuia/faro/contract"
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

func (n NodeLoad) fits(need Need) bool {
	return n.Placeable && n.UsedCPU+need.CPUTokens <= n.CPUTokens && n.UsedMem+need.MemMiB <= n.MemMiB
}

// Place is the one rule that decides where a check runs: the first node, in config order, that fits the whole
// need now; else nowhere (an empty where), and the check waits for the host in the broker, without bound, where
// the broker orders it with every other waiter. Faro never waits for check capacity itself, so a request is never
// re-made. A later filter or stage joins here, not in the queue's branches.
func Place(need Need, nodes []NodeLoad) contract.Key {
	for _, n := range nodes {
		if n.fits(need) {
			return n.ID
		}
	}
	return ""
}

// checkPlacer places the waiting checks of one evaluation, charging each placement on a node to it so the next
// check of the pass sees what is left.
type checkPlacer struct {
	nodes []NodeLoad
}

func newCheckPlacer(s Snapshot, runs []indexedRun) *checkPlacer {
	p := &checkPlacer{}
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
		if i, ok := index[r.run.Placement]; ok {
			p.nodes[i].UsedCPU += r.run.Need.CPUTokens
			p.nodes[i].UsedMem += r.run.Need.MemMiB
		}
	}
	return p
}

// place decides one waiting check and charges a node placement.
func (p *checkPlacer) place(need Need) contract.Key {
	where := Place(need, p.nodes)
	for i := range p.nodes {
		if where != "" && p.nodes[i].ID == where {
			p.nodes[i].UsedCPU += need.CPUTokens
			p.nodes[i].UsedMem += need.MemMiB
		}
	}
	return where
}
