package ui

import (
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildHealth renders the header: status, revision, as of, slots, paused,
// broker, alerts, previews and, per account, its limit chips and usage
// pill.
func buildHealth(reads screenReads, now time.Time) healthView {
	if reads.healthFail != nil {
		return healthView{Error: "health unavailable"}
	}
	h := reads.health
	v := healthView{
		Status: string(h.Status), Revision: shortSHA(h.Revision),
		AgentSlots: itoa(h.Switches.AgentSlots), Paused: h.Switches.Paused,
		Broker: brokerText(h.Broker),
	}
	v.AsOf, v.AsOfTitle = asOf(now, h.CheckedAt)
	for _, a := range h.OpenAlerts {
		v.OpenAlerts = append(v.OpenAlerts, string(a.Kind)+": "+a.Subject)
	}
	for _, wt := range h.WorkTypes {
		if wt.Status == contract.HealthWorkTypesElemStatusPreview {
			v.Previews = append(v.Previews, string(wt.Name)+" v"+itoa(wt.Version)+" preview: "+strings.Join(keys(wt.Gaps), ", "))
		}
	}
	if reads.queueFail == nil {
		for _, a := range reads.queue.Accounts {
			v.Accounts = append(v.Accounts, accountViewOf(a, reads, now))
		}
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

// accountViewOf is the account's header: the switch and spend from the queue read, its chips from the quota read.
func accountViewOf(a contract.QueueAccount, reads screenReads, now time.Time) accountView {
	v := accountView{ID: string(a.AccountID), Off: a.SwitchedOff}
	v.Pill = usagePillView{
		ID: string(a.AccountID), Cost24h: moneyOrDash(a.Usage24H.CostUSD, a.Usage24H.Partial),
		Cost7d: moneyOrDash(a.Usage7D.CostUSD, a.Usage7D.Partial),
	}
	if reads.quotaFail != nil {
		v.Chips = []chip{{Text: "quota unknown", Status: "unknown"}}
		return v
	}
	for _, q := range reads.quota.Accounts {
		if q.AccountID != a.AccountID {
			continue
		}
		v.SignedOut = q.State == contract.QuotaAccountStateSignedOut
		v.NoWindows = len(q.Pools) == 0
		for _, pool := range q.Pools {
			for _, win := range pool.Windows {
				v.Chips = append(v.Chips, chipOf(pool.Pool, win, now))
			}
		}
	}
	return v
}

// chipOf names the pool only when it is not the account's one default pool.
func chipOf(pool contract.QuotaName, w contract.QuotaWindow, now time.Time) chip {
	status := "unknown"
	if w.Status != nil {
		status = string(*w.Status)
	}
	c := chip{Text: string(w.Window), Status: status}
	if pool != "default" {
		c.Text = string(pool) + " " + c.Text
	}
	if w.ResetsAt != nil {
		if at, err := time.Parse(time.RFC3339Nano, string(*w.ResetsAt)); err == nil {
			c.Reset = "resets " + relative(now, at)
		}
	}
	return c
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
		v.AgentRuns = itoa(activeRunCount(reads.queue.StageRuns))
		sum, partial := spendAcross(reads.queue.Accounts)
		v.Spend = moneyOrDash(sum, partial)
	}
	if reads.backlogFail == nil {
		v.Backlog = itoa(len(reads.backlog.Items))
		if reads.backlog.NextBeforeSeq != nil {
			v.Backlog += "+"
		}
	}
	if reads.healthFail == nil {
		v.Slots = itoa(reads.health.Switches.AgentSlots)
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
