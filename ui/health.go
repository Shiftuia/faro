package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildHealth renders the header: status, revision, as of, slots, paused,
// broker, alerts, previews and one row per account, usable ones first.
func buildHealth(reads screenReads, now time.Time) healthView {
	if reads.healthFail != nil {
		return healthView{Error: "health unavailable"}
	}
	h := reads.health
	v := healthView{
		Status: string(h.Status), Revision: shortSHA(h.Revision),
		Slots: itoa(h.Switches.AgentSlots) + " agent slots", Paused: h.Switches.Paused,
		Broker: brokerText(h.Broker), AsOf: timeOf(h.CheckedAt, now),
	}
	for _, a := range h.OpenAlerts {
		v.OpenAlerts = append(v.OpenAlerts, string(a.Kind)+": "+a.Subject)
	}
	for _, wt := range h.WorkTypes {
		if wt.Status == contract.HealthWorkTypesElemStatusPreview {
			v.Previews = append(v.Previews, string(wt.Name)+" v"+itoa(wt.Version)+" preview: "+strings.Join(keys(wt.Gaps), ", "))
		}
	}
	if reads.queueFail == nil {
		v.Slots = itoa(activeRunCount(reads.queue.StageRuns)) + " of " + v.Slots + " busy"
		v.Accounts, v.Off = orderAccounts(reads, now)
		if h := reads.queue.Halt; h != nil {
			v.Halted = "HALTED by " + h.Actor.ID + ": " + string(h.Reason)
		}
	}
	return v
}

func keys(ks []contract.Key) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = string(k)
	}
	return out
}

// brokerText names the broker only while it is not reachable, compatible
// and ok: the normal case says nothing.
func brokerText(b contract.HealthBroker) string {
	var parts []string
	if !b.Reachable {
		parts = append(parts, "unreachable")
	}
	if !b.Compatible {
		parts = append(parts, "incompatible")
	}
	if b.Health != nil && *b.Health != contract.HealthBrokerHealthOk {
		parts = append(parts, string(*b.Health))
	}
	return strings.Join(parts, ", ")
}

// parseTime reads a quota timestamp, nil for an absent or unreadable one.
func parseTime(ts *contract.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, string(*ts))
	if err != nil {
		return nil
	}
	return &at
}

// usedShare is a window's used percent as a number; only called for a window that has one.
func usedShare(w contract.QuotaWindow) float64 {
	share, _ := strconv.ParseFloat(string(*w.UsedPct), 64)
	return share
}

// buildCounts renders the counter strip: a count whose read failed shows no
// digit.
func buildCounts(reads screenReads, now time.Time) countsView {
	var v countsView
	if reads.runningFail == nil {
		v.Running = itoa(len(reads.running.Items))
	}
	if reads.blockedFail == nil {
		v.Gated = itoa(len(reads.blocked.Items))
	}
	if reads.queueFail == nil {
		v.Queued = itoa(len(reads.queue.Tasks))
		sum, partial := spendAcross(reads.queue.Accounts)
		v.Spend = moneyOrDash(sum, partial)
	}
	if reads.backlogFail == nil {
		v.Backlog = itoa(len(reads.backlog.Items))
		if reads.backlog.NextBeforeSeq != nil {
			v.Backlog += "+"
		}
	}
	if reads.cancelledFail == nil {
		v.Failed = itoa(failedWithin24h(reads.cancelled.Items, reads.queue, reads.queueFail, now))
	}
	return v
}

// activeRunCount is the runs that take an agent slot, the way the scheduler counts them against
// agent_slots: execute runs that are not waiting; a check or delivery run
// holds no slot.
func activeRunCount(runs []contract.QueueStageRunsElem) int {
	n := 0
	for _, r := range runs {
		if holdsAgentSlot(r) {
			n++
		}
	}
	return n
}

// spendAcross sums the accounts' known 24 h costs: nil while none is known,
// partial while any account's is null or itself partial.
func spendAcross(accounts []contract.QueueAccount) (sum *contract.Decimal, partial bool) {
	var raw []string
	for _, a := range accounts {
		if a.Usage24H.CostUSD == nil {
			partial = true
			continue
		}
		raw = append(raw, string(*a.Usage24H.CostUSD))
		if a.Usage24H.Partial {
			partial = true
		}
	}
	if raw == nil {
		return nil, false
	}
	total := contract.Decimal(sumDecimals(raw))
	return &total, partial
}

// failedWithin24h counts cancelled tasks whose current stage's latest
// attempt failed and which closed in the 24 h before the queue's
// computed_at.
func failedWithin24h(items []contract.TaskSummary, q contract.Queue, qFail *readFailure, now time.Time) int {
	window := now
	if qFail == nil {
		if at, err := time.Parse(time.RFC3339Nano, string(q.ComputedAt)); err == nil {
			window = at
		}
	}
	n := 0
	for _, t := range items {
		if _, failed := failedNode(t.Pipeline); t.ClosedAt == nil || !failed {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, string(*t.ClosedAt))
		if err == nil && window.Sub(at) >= 0 && window.Sub(at) <= 24*time.Hour {
			n++
		}
	}
	return n
}
