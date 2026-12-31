// Package node is the one owner of the live facts of the executors a check may run on: the health of the LAN nodes
// and the host's free room. It speaks core's own words (node, probe, placeable) and knows nothing of how a node or a
// broker is reached.
package node

import (
	"context"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
)

const (
	// startFailedFor is how long a failed check start keeps its node out of placement unless a probe follows.
	startFailedFor = 5 * time.Minute
	// overdueAfter is how long a node stays unhealthy before it raises node_unhealthy.
	overdueAfter = 30 * time.Minute
	// declinedFor is how long a declined check keeps the host out of placement, so that a host that shows room and
	// declines anyway is not asked again at once.
	declinedFor  = time.Minute
	timestampFmt = "2006-01-02T15:04:05.000000000Z"
)

// Facts is what one probe that reached a node read.
type Facts struct {
	// RuntimeOK is whether the node's container runtime answered.
	RuntimeOK       bool
	Loadavg1M       contract.Decimal
	MemAvailableMiB int
	DiskFreeMiB     int
}

// Prober is the port a probe goes through; an adapter implements it for one way to reach a node. An error is a
// node that did not answer.
type Prober interface {
	Probe(ctx context.Context, n contract.NodeRow) (Facts, error)
}

// Check is a check run faro holds on a node: what a node's usage is the sum of.
type Check struct {
	Node      contract.Key
	TaskSeq   contract.Seq
	RunID     contract.UUID
	CPUTokens int
	MemMiB    int
}

// state is what the book knows of one node.
type state struct {
	row contract.NodeRow
	// probed says a probe has run and reached that the latest one got an answer; facts and seenAt are the latest
	// answer, kept while a later probe fails (a zero seenAt: none yet).
	probed, reached bool
	facts           Facts
	seenAt          time.Time
	// okSince is the latest ok probe, or the book's start before any: the clock of overdue.
	okSince time.Time
	// failedAt is the latest check start that failed to reach the node, zero when none.
	failedAt time.Time
}

// Book is the health of every configured node and the host's room. It is a value: each change returns a new one.
type Book struct {
	minDiskMiB int
	nodes      []state
	// hostRoom is what the host's broker last said is free, nil while nobody knows; declinedAt is the latest check
	// the host declined, zero when none.
	hostRoom   *contract.CapacityRow
	declinedAt time.Time
}

// NewBook starts a book of cfg's nodes at at, none probed yet.
func NewBook(cfg contract.Config, at time.Time) Book {
	b := Book{minDiskMiB: cfg.Limits.NodeMinFreeDiskMiB, nodes: make([]state, len(cfg.Nodes))}
	for i, n := range cfg.Nodes {
		b.nodes[i] = state{row: n, okSince: at}
	}
	return b
}

func (b Book) with(id contract.Key, change func(*state)) Book {
	out := b
	out.nodes = slices.Clone(b.nodes)
	for i := range out.nodes {
		if out.nodes[i].row.ID == id {
			change(&out.nodes[i])
		}
	}
	return out
}

// Probed records the answer of a probe at at: facts, or the error of a node that did not answer. A probe ends a
// start failure: its verdict is the newer fact.
func (b Book) Probed(id contract.Key, at time.Time, facts Facts, err error) Book {
	return b.with(id, func(s *state) {
		s.probed, s.failedAt = true, time.Time{}
		s.reached = err == nil
		if err != nil {
			return
		}
		s.facts, s.seenAt = facts, at
		if b.verdict(*s, at) == "" {
			s.okSince = at
		}
	})
}

// StartFailed records a check start that failed to reach the node.
func (b Book) StartFailed(id contract.Key, at time.Time) Book {
	return b.with(id, func(s *state) { s.failedAt = at })
}

// HostSampled records what the host had free, nil while it is unknown.
func (b Book) HostSampled(room *contract.CapacityRow) Book {
	b.hostRoom = room
	return b
}

// HostDeclined records that the host declined a check at at.
func (b Book) HostDeclined(at time.Time) Book {
	b.declinedAt = at
	return b
}

// HostRoom is what a check may take of the host at now: nil while nobody knows, and nothing for a while after a
// decline.
func (b Book) HostRoom(now time.Time) *contract.CapacityRow {
	switch {
	case b.hostRoom == nil:
		return nil
	case !b.declinedAt.IsZero() && now.Before(b.declinedAt.Add(declinedFor)):
		return &contract.CapacityRow{}
	}
	room := *b.hostRoom
	return &room
}

// verdict is why the node takes no check at now, empty while it does.
func (b Book) verdict(s state, now time.Time) contract.NodeUnhealthyReason {
	switch {
	case !s.probed:
		return contract.NodeUnhealthyReasonNotProbed
	case !s.reached:
		return contract.NodeUnhealthyReasonUnreachable
	case !s.facts.RuntimeOK:
		return contract.NodeUnhealthyReasonRuntimeFailed
	case s.facts.DiskFreeMiB < b.minDiskMiB:
		return contract.NodeUnhealthyReasonDiskLow
	case !s.failedAt.IsZero() && now.Before(s.failedAt.Add(startFailedFor)):
		return contract.NodeUnhealthyReasonStartFailed
	}
	return ""
}

// Placeable lists the nodes that take a check at now, in config order.
func (b Book) Placeable(now time.Time) []contract.Key {
	var out []contract.Key
	for _, s := range b.nodes {
		if b.verdict(s, now) == "" {
			out = append(out, s.row.ID)
		}
	}
	return out
}

// Overdue lists the nodes that have taken no check for 30 minutes since their last ok probe, in config order.
func (b Book) Overdue(now time.Time) []contract.Key {
	var out []contract.Key
	for _, s := range b.nodes {
		if b.verdict(s, now) != "" && !now.Before(s.okSince.Add(overdueAfter)) {
			out = append(out, s.row.ID)
		}
	}
	return out
}

// Statuses is the node part of GET /v1/nodes: one row per configured node, in config order, with the checks given
// counted against the node they name. Checks on a node the book does not know are left out.
func (b Book) Statuses(now time.Time, checks []Check) []contract.NodeStatus {
	out := make([]contract.NodeStatus, 0, len(b.nodes))
	for _, s := range b.nodes {
		st := contract.NodeStatus{ID: s.row.ID, Status: contract.NodeStatusStatusOk, CPUTokens: s.row.CPUTokens,
			MemMiB: s.row.MemMiB, Checks: []contract.NodeCheck{}}
		if reason := b.verdict(s, now); reason != "" {
			st.Status, st.Reason = contract.NodeStatusStatusUnhealthy, &reason
		}
		if !s.seenAt.IsZero() {
			st.Loadavg1M, st.MemAvailableMiB, st.DiskFreeMiB = &s.facts.Loadavg1M, &s.facts.MemAvailableMiB, &s.facts.DiskFreeMiB
			seen := contract.Timestamp(s.seenAt.UTC().Format(timestampFmt))
			st.LastSeen = &seen
		}
		for _, c := range checks {
			if c.Node == s.row.ID {
				st.CPUTokensUsed += c.CPUTokens
				st.MemMiBUsed += c.MemMiB
				st.Checks = append(st.Checks, contract.NodeCheck{TaskSeq: c.TaskSeq, StageRunID: c.RunID})
			}
		}
		out = append(out, st)
	}
	return out
}

// Host is the placement of a check that runs on faro's own host; no node may take this id.
const Host contract.Key = "host"

// Executors are the executors a check is tried on, in preference order: the configured one, else the nodes in
// config order and then the host, so that agents keep the host while a node is free.
func Executors(cfg contract.Config) []contract.Key {
	if len(cfg.CheckExecutors) > 0 {
		return cfg.CheckExecutors
	}
	out := make([]contract.Key, 0, len(cfg.Nodes)+1)
	for _, n := range cfg.Nodes {
		out = append(out, n.ID)
	}
	return append(out, Host)
}

// CheckCapacity is the config capacity row a check stage declares: the default need of a check and the ceiling a
// repo's own check size is bounded by.
const CheckCapacity = "check"

// RemoteCheckCapacity is the config capacity row a check placed on a node takes from the host while its container
// runs on the node.
const RemoteCheckCapacity = "remote-check"
