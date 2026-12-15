package step4_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

// Task 17707 (remote check placement): node health has one owner, the pure value node.Book, built from config's
// [[nodes]] and limits.node_min_free_disk_mib. Probes reach it through the core-owned port node.Prober (an error is
// an unreachable node; Facts.RuntimeOK false is a container runtime that did not answer). A check start the payload
// reports as failing to reach its node (transient spawn_error) is StartFailed: the node is unhealthy start_failed for
// 5 minutes unless a probe follows, whose verdict then applies. Placeable lists the ok nodes in config order, the
// queue's Snapshot.PlaceableNodes; Statuses is the node part of GET /v1/nodes; Overdue names the nodes unhealthy since
// their last ok probe (or since the book was made) for 30 minutes, which raise node_unhealthy.

var bookStart = time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)

func after(d time.Duration) time.Time { return bookStart.Add(d) }

func nodeConfig(t *testing.T) contract.Config {
	t.Helper()
	cfg := example[contract.Config](t, "config.example")
	cfg.Nodes = []contract.NodeRow{nodeRow("mini", 8, 18432), nodeRow("spare", 4, 8192)}
	cfg.Capacity = contract.ConfigCapacity{"agent": cfg.Capacity["agent"], "light": cfg.Capacity["light"],
		"remote-check": {CPUTokens: 1, MemMiB: 512}}
	cfg.Limits.NodeMinFreeDiskMiB = 20480
	return cfg
}

func okFacts() node.Facts {
	return node.Facts{RuntimeOK: true, Loadavg1M: "1.25", MemAvailableMiB: 15000, DiskFreeMiB: 120000}
}

// fakeProber answers each node from a table; a node without an entry is unreachable. It is the port's test fake.
type fakeProber map[contract.Key]node.Facts

func (f fakeProber) Probe(_ context.Context, n contract.NodeRow) (node.Facts, error) {
	if facts, ok := f[n.ID]; ok {
		return facts, nil
	}
	return node.Facts{}, errors.New("no route to " + string(n.Ssh))
}

var _ node.Prober = fakeProber{}

// probeAll is one maintenance tick: every configured node through the port, in config order.
func probeAll(t *testing.T, b node.Book, cfg contract.Config, p node.Prober, at time.Time) node.Book {
	t.Helper()
	for _, n := range cfg.Nodes {
		facts, err := p.Probe(t.Context(), n)
		b = b.Probed(n.ID, at, facts, err)
	}
	return b
}

func statusOf(t *testing.T, b node.Book, now time.Time, id contract.Key) contract.NodeStatus {
	t.Helper()
	for _, s := range b.Statuses(now, nil) {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no status for node %s", id)
	return contract.NodeStatus{}
}

func wantHealth(t *testing.T, s contract.NodeStatus, status contract.NodeStatusStatus, reason contract.NodeUnhealthyReason) {
	t.Helper()
	equal(t, string(s.ID)+" status", s.Status, status)
	if reason == "" {
		if s.Reason != nil {
			t.Fatalf("%s reason %q, want null while ok", s.ID, *s.Reason)
		}
		return
	}
	if s.Reason == nil || *s.Reason != reason {
		t.Fatalf("%s reason %v, want %s", s.ID, s.Reason, reason)
	}
}

func TestNodesAreNotPlaceableBeforeTheirFirstProbe(t *testing.T) {
	cfg := nodeConfig(t)
	b := node.NewBook(cfg, bookStart)
	equal(t, "placeable", len(b.Placeable(bookStart)), 0)
	got := b.Statuses(bookStart, nil)
	equal(t, "node rows", len(got), 2)
	unhealthy, notProbed := contract.NodeStatusStatusUnhealthy, contract.NodeUnhealthyReasonNotProbed
	equal(t, "mini before a probe", got[0], contract.NodeStatus{ID: "mini", Status: unhealthy, Reason: &notProbed,
		CPUTokens: 8, MemMiB: 18432, Checks: []contract.NodeCheck{}})
	equal(t, "spare is second, in config order", got[1].ID, contract.Key("spare"))
	equal(t, "without nodes", len(node.NewBook(example[contract.Config](t, "config.example"), bookStart).Statuses(bookStart, nil)), 0)
}

func TestAProbeDecidesANodesHealth(t *testing.T) {
	cfg := nodeConfig(t)
	at := after(time.Minute)
	b := probeAll(t, node.NewBook(cfg, bookStart), cfg, fakeProber{"mini": okFacts()}, at)
	mini := statusOf(t, b, at, "mini")
	wantHealth(t, mini, contract.NodeStatusStatusOk, "")
	equal(t, "load", mini.Loadavg1M, ptr(contract.Decimal("1.25")))
	equal(t, "memory", mini.MemAvailableMiB, ptr(15000))
	equal(t, "disk", mini.DiskFreeMiB, ptr(120000))
	equal(t, "last seen", mini.LastSeen, ptr(contract.Timestamp("2026-12-13T09:01:00.000000000Z")))
	spare := statusOf(t, b, at, "spare")
	wantHealth(t, spare, contract.NodeStatusStatusUnhealthy, contract.NodeUnhealthyReasonUnreachable)
	if spare.LastSeen != nil || spare.DiskFreeMiB != nil {
		t.Fatalf("an unreachable node shows last_seen %v and disk %v, want null", spare.LastSeen, spare.DiskFreeMiB)
	}
	equal(t, "placeable", b.Placeable(at), []contract.Key{"mini"})

	for _, tc := range []struct {
		name   string
		facts  node.Facts
		reason contract.NodeUnhealthyReason
	}{
		{"runtime down", node.Facts{RuntimeOK: false, Loadavg1M: "0.1", MemAvailableMiB: 15000, DiskFreeMiB: 120000}, contract.NodeUnhealthyReasonRuntimeFailed},
		{"disk below the minimum", node.Facts{RuntimeOK: true, Loadavg1M: "0.1", MemAvailableMiB: 15000, DiskFreeMiB: 20479}, contract.NodeUnhealthyReasonDiskLow},
		{"disk at the minimum", node.Facts{RuntimeOK: true, Loadavg1M: "0.1", MemAvailableMiB: 15000, DiskFreeMiB: 20480}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			later := after(2 * time.Minute)
			got := b.Probed("mini", later, tc.facts, nil)
			s := statusOf(t, got, later, "mini")
			if tc.reason == "" {
				wantHealth(t, s, contract.NodeStatusStatusOk, "")
				equal(t, "placeable", got.Placeable(later), []contract.Key{"mini"})
				return
			}
			wantHealth(t, s, contract.NodeStatusStatusUnhealthy, tc.reason)
			equal(t, "last seen of a probe that reached it", s.LastSeen, ptr(contract.Timestamp("2026-12-13T09:02:00.000000000Z")))
			equal(t, "placeable", len(got.Placeable(later)), 0)
		})
	}
	// Book is a value: a probe recorded on a copy leaves the original as it was.
	_ = b.Probed("mini", after(3*time.Minute), node.Facts{}, errors.New("down"))
	wantHealth(t, statusOf(t, b, at, "mini"), contract.NodeStatusStatusOk, "")
}

// TestAStartFailureMarksANodeUnhealthyUntilAProbeOrFiveMinutes: an unhealthy node is skipped, and a good probe
// clears it.
func TestAStartFailureMarksANodeUnhealthyUntilAProbeOrFiveMinutes(t *testing.T) {
	cfg := nodeConfig(t)
	p := fakeProber{"mini": okFacts(), "spare": okFacts()}
	b := probeAll(t, node.NewBook(cfg, bookStart), cfg, p, after(time.Minute))
	failed := b.StartFailed("mini", after(2*time.Minute))
	for _, d := range []time.Duration{2 * time.Minute, 6*time.Minute + 59*time.Second} {
		wantHealth(t, statusOf(t, failed, after(d), "mini"), contract.NodeStatusStatusUnhealthy, contract.NodeUnhealthyReasonStartFailed)
		equal(t, "placeable after a start failure", failed.Placeable(after(d)), []contract.Key{"spare"})
	}
	wantHealth(t, statusOf(t, failed, after(7*time.Minute), "mini"), contract.NodeStatusStatusOk, "")
	equal(t, "placeable after 5 minutes", failed.Placeable(after(7*time.Minute)), []contract.Key{"mini", "spare"})

	cleared := probeAll(t, failed, cfg, p, after(3*time.Minute))
	wantHealth(t, statusOf(t, cleared, after(3*time.Minute), "mini"), contract.NodeStatusStatusOk, "")
	equal(t, "placeable after a good probe", cleared.Placeable(after(3*time.Minute)), []contract.Key{"mini", "spare"})

	down := probeAll(t, failed, cfg, fakeProber{"spare": okFacts()}, after(3*time.Minute))
	wantHealth(t, statusOf(t, down, after(10*time.Minute), "mini"), contract.NodeStatusStatusUnhealthy, contract.NodeUnhealthyReasonUnreachable)
}

func TestStatusesCountTheChecksFaroRunsOnEachNode(t *testing.T) {
	cfg := nodeConfig(t)
	at := after(time.Minute)
	b := probeAll(t, node.NewBook(cfg, bookStart), cfg, fakeProber{"mini": okFacts(), "spare": okFacts()}, at)
	checks := []node.Check{
		{Node: "mini", TaskSeq: 41, RunID: id(41), CPUTokens: 4, MemMiB: 4096},
		{Node: "spare", TaskSeq: 42, RunID: id(42), CPUTokens: 2, MemMiB: 2048},
		{Node: "mini", TaskSeq: 43, RunID: id(43), CPUTokens: 2, MemMiB: 7168},
		{Node: "gone", TaskSeq: 44, RunID: id(44), CPUTokens: 8, MemMiB: 8192},
	}
	got := b.Statuses(at, checks)
	equal(t, "rows", len(got), 2)
	equal(t, "mini used", [2]int{got[0].CPUTokensUsed, got[0].MemMiBUsed}, [2]int{6, 11264})
	equal(t, "mini totals", [2]int{got[0].CPUTokens, got[0].MemMiB}, [2]int{8, 18432})
	equal(t, "mini checks", got[0].Checks, []contract.NodeCheck{{TaskSeq: 41, StageRunID: id(41)}, {TaskSeq: 43, StageRunID: id(43)}})
	equal(t, "spare used", [2]int{got[1].CPUTokensUsed, got[1].MemMiBUsed}, [2]int{2, 2048})
	equal(t, "spare checks", got[1].Checks, []contract.NodeCheck{{TaskSeq: 42, StageRunID: id(42)}})
}

func TestANodeUnhealthyForThirtyMinutesIsOverdue(t *testing.T) {
	cfg := nodeConfig(t)
	p := fakeProber{"mini": okFacts()}
	b := node.NewBook(cfg, bookStart)
	for m := 1; m <= 29; m++ {
		b = probeAll(t, b, cfg, p, after(time.Duration(m)*time.Minute))
	}
	equal(t, "overdue at 29 minutes", len(b.Overdue(after(29*time.Minute+59*time.Second))), 0)
	equal(t, "overdue at 30 minutes", b.Overdue(after(30*time.Minute)), []contract.Key{"spare"})

	b = b.Probed("spare", after(31*time.Minute), okFacts(), nil)
	equal(t, "overdue after a good probe", len(b.Overdue(after(31*time.Minute))), 0)
	b = b.Probed("spare", after(32*time.Minute), node.Facts{}, errors.New("down"))
	equal(t, "overdue 29 minutes after the last ok probe", len(b.Overdue(after(60*time.Minute))), 0)
	equal(t, "overdue 30 minutes after the last ok probe", b.Overdue(after(61*time.Minute)), []contract.Key{"spare"})
}

// AC-1: a 0-token check on a node adds 0 to cpu_tokens_used while still counting its memory.
func TestZeroCPUTokenCheckAddsZeroNodeTokensUsed(t *testing.T) {
	cfg := nodeConfig(t)
	at := after(time.Minute)
	b := probeAll(t, node.NewBook(cfg, bookStart), cfg, fakeProber{"mini": okFacts(), "spare": okFacts()}, at)
	checks := []node.Check{{Node: "mini", TaskSeq: 51, RunID: id(51), CPUTokens: 0, MemMiB: 512}}
	got := b.Statuses(at, checks)
	equal(t, "mini used", [2]int{got[0].CPUTokensUsed, got[0].MemMiBUsed}, [2]int{0, 512})
	equal(t, "mini checks", got[0].Checks, []contract.NodeCheck{{TaskSeq: 51, StageRunID: id(51)}})
}
