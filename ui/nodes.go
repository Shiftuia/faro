package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildNodes renders the Nodes panel from faro's own /v1/nodes read: a failed read shows one error
// line, and a faro with zero nodes shows no panel at all (Present false).
func buildNodes(reads screenReads, now time.Time) nodesView {
	if reads.nodesFail != nil {
		return nodesView{Present: true, Error: "nodes unavailable"}
	}
	v := nodesView{Present: len(reads.nodes.Nodes) > 0}
	for _, n := range reads.nodes.Nodes {
		v.Rows = append(v.Rows, nodeRowOf(n, now))
	}
	return v
}

// nodeRowOf is one node's line. The probe facts are shown only once a probe reached the node, so a
// node never probed shows its capacity and no invented zeros.
func nodeRowOf(n contract.NodeStatus, now time.Time) nodeRow {
	r := nodeRow{
		ID: string(n.ID), Status: string(n.Status), Healthy: n.Status == contract.NodeStatusStatusOk,
		CPU: itoa(n.CPUTokensUsed) + "/" + itoa(n.CPUTokens),
		Mem: gib(n.MemMiBUsed) + "/" + gib(n.MemMiB) + " GiB",
	}
	if n.Reason != nil {
		r.Reason = string(*n.Reason)
	}
	for _, c := range n.Checks {
		r.Checks = append(r.Checks, itoa(int(c.TaskSeq)))
	}
	if n.Loadavg1M != nil {
		r.Load = string(*n.Loadavg1M)
	}
	if n.MemAvailableMiB != nil {
		r.MemAvailable = gib(*n.MemAvailableMiB) + " GiB"
	}
	if n.DiskFreeMiB != nil {
		r.DiskFree = gib(*n.DiskFreeMiB) + " GiB"
	}
	if n.LastSeen != nil {
		r.LastSeen, r.LastSeenTitle = asOf(now, *n.LastSeen)
	}
	return r
}

// gib is mebibytes as GiB with one decimal, none for a whole number.
func gib(mib int) string {
	s := strconv.FormatFloat(float64(mib)/1024, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}
