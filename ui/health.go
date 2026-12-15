package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildHealth renders the header: status, revision, as of, slots, paused,
// broker, alerts, previews and one row per account.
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

// accountViewOf is the account's row and the line under it of each pool: the switch and spend from the queue read,
// its windows from the quota read. The bar is the highest share among the windows that have not reset; an account
// with none reads "working" with the age of its last successful turn when no later observation contradicts it (a
// success reports no usage), else "no data" with the age of what it last reported, never a fake 0 %. The account is
// at its limit only when every pool with windows is blocked: a pool metered on its own leaves the others usable.
func accountViewOf(a contract.QueueAccount, reads screenReads, now time.Time) accountView {
	v := accountView{ID: string(a.AccountID), CLI: string(a.CLI)}
	if a.Usage24H.CostUSD != nil {
		v.Spend = moneyOrDash(a.Usage24H.CostUSD, a.Usage24H.Partial)
		if a.Usage7D.CostUSD != nil {
			v.SpendTitle = "24h, 7d " + moneyOrDash(a.Usage7D.CostUSD, a.Usage7D.Partial)
		}
	}
	if reads.quotaFail != nil {
		v.Class, v.State = "nodata", "quota unknown"
		return v
	}
	var signedOut bool
	var best *contract.QuotaWindow
	var blocked *time.Time // the earliest end of the pools' blocks, while every pool is blocked
	allBlocked := false
	var newest *time.Time
	var lastSuccess *time.Time
	for _, q := range reads.quota.Accounts {
		if q.AccountID != a.AccountID {
			continue
		}
		signedOut = q.State == contract.QuotaAccountStateSignedOut
		lastSuccess = parseTime(q.LastSuccessAt)
		allBlocked = len(q.Pools) > 0
		for _, pool := range q.Pools {
			p := poolViewOf(pool, now)
			v.Pools = append(v.Pools, p.view)
			if p.blocked == nil {
				allBlocked = false
			} else if blocked == nil || p.blocked.Before(*blocked) {
				blocked = p.blocked
			}
			if p.best != nil && (best == nil || usedShare(*p.best) > usedShare(*best)) {
				best = p.best
			}
			for _, w := range pool.Windows {
				if at := parseTime(&w.ObservedAt); at != nil && (newest == nil || at.After(*newest)) {
					newest = at
				}
			}
		}
	}
	if best != nil {
		v.Percent = string(*best.UsedPct)
		if reset := parseTime(best.ResetsAt); reset != nil {
			v.Reset = "resets " + relative(now, *reset)
		}
		if best.Freshness == contract.QuotaWindowFreshnessStale {
			v.Age = relative(now, now.Add(-time.Duration(best.AgeS)*time.Second))
		}
	}
	switch {
	case signedOut:
		v.Class, v.State = "signed-out", "signed out"
	case a.SwitchedOff:
		v.Class, v.State = "off", "off"
	case allBlocked:
		v.Class, v.State, v.Reset = "limit", limitReached(*blocked), ""
	case best == nil && lastSuccess != nil && (newest == nil || lastSuccess.After(*newest)):
		v.Class, v.State, v.Age = "working", "working", relative(now, *lastSuccess)
	case best == nil:
		v.Class, v.State = "nodata", "no data"
		if newest != nil {
			v.Age = relative(now, *newest)
		}
	}
	return v
}

// limitReached is the state phrase of a block that ends at until.
func limitReached(until time.Time) string {
	return "limit reached until " + until.Local().Format("15:04")
}

// pool is what one pool's windows say: its line, the window that constrains it most and when its block ends.
type pool struct {
	view    poolView
	best    *contract.QuotaWindow
	blocked *time.Time
}

// poolViewOf is the line of one pool: its most constraining window not yet reset as a bar with its percent and
// reset, the others as "window pct", the age when that window is stale and "unknown" when no window of the pool
// holds. A window that does not apply has no share and shows none, never 0 %.
func poolViewOf(q contract.QuotaPool, now time.Time) pool {
	p := pool{view: poolView{Name: string(q.Pool)}}
	if at := parseTime(q.BlockedUntil); at != nil && at.After(now) {
		p.blocked = at
		p.view.Class, p.view.State = "limit", limitReached(*at)
	}
	var newest *contract.QuotaWindow // the freshest window that still holds
	for i, w := range q.Windows {
		if w.Freshness != contract.QuotaWindowFreshnessUnknown && (newest == nil || w.AgeS < newest.AgeS) {
			newest = &q.Windows[i]
		}
		if reset := parseTime(w.ResetsAt); w.UsedPct != nil && (reset == nil || reset.After(now)) &&
			(p.best == nil || usedShare(w) > usedShare(*p.best)) {
			p.best = &q.Windows[i]
		}
	}
	if newest == nil && p.blocked == nil {
		p.view.State = "unknown"
	}
	if p.best == nil {
		// Only windows that carry no share (one that does not apply now) hold: the line still says how old that is.
		if newest != nil && newest.Freshness == contract.QuotaWindowFreshnessStale {
			p.view.Age = relative(now, now.Add(-time.Duration(newest.AgeS)*time.Second))
		}
		return p
	}
	p.view.Percent = string(*p.best.UsedPct)
	if p.blocked == nil {
		if reset := parseTime(p.best.ResetsAt); reset != nil {
			p.view.Reset = "resets " + relative(now, *reset)
		}
	}
	if p.best.Freshness == contract.QuotaWindowFreshnessStale {
		p.view.Age = relative(now, now.Add(-time.Duration(p.best.AgeS)*time.Second))
	}
	for i, w := range q.Windows {
		if reset := parseTime(w.ResetsAt); &q.Windows[i] != p.best && w.UsedPct != nil && (reset == nil || reset.After(now)) {
			p.view.Others = append(p.view.Others, string(w.Window)+" "+string(*w.UsedPct)+"%")
		}
	}
	return p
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
