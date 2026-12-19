package ui

import (
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// orderAccounts is the accounts block: usable rows first (working, then available), then limited ones soonest back
// first, each group in config order; the off and signed-out ones, whose numbers are stale, are returned apart.
func orderAccounts(reads screenReads, now time.Time) (shown, off []accountView) {
	for _, a := range reads.queue.Accounts {
		v := accountViewOf(a, reads, now)
		if rank(v) == rankOff {
			off = append(off, v)
		} else {
			shown = append(shown, v)
		}
	}
	slices.SortStableFunc(shown, func(a, b accountView) int {
		if r := rank(a) - rank(b); r != 0 {
			return r
		}
		return a.back.Compare(b.back)
	})
	return shown, off
}

const (
	rankWorking = iota
	rankAvailable
	rankLimited
	rankOff
)

func rank(v accountView) int {
	switch v.Class {
	case "working":
		return rankWorking
	case "available":
		return rankAvailable
	case "limit":
		return rankLimited
	}
	return rankOff
}

// accountViewOf is the account's row and the line under it of each pool whose reading differs from the row's: the
// switch, spend and running runs from the queue read, its windows from the quota read. The status word is one
// precedence: signed out, off, limited (every pool that has windows is blocked), working (a run holding an agent
// slot is routed to it), else available. A block is a limit only while it holds (poolViewOf decides, once); the
// bar is the most constraining window among the pools that are not blocked, so an account that can still work
// never shows the 100 % of an exhausted pool, and never a fake 0 %.
func accountViewOf(a contract.QueueAccount, reads screenReads, now time.Time) accountView {
	v := accountView{ID: string(a.AccountID), CLI: string(a.CLI)}
	if a.Usage24H.CostUSD != nil && !isZeroDecimal(string(*a.Usage24H.CostUSD)) {
		v.Spend = moneyOrDash(a.Usage24H.CostUSD, a.Usage24H.Partial)
		if a.Usage7D.CostUSD != nil {
			v.SpendTitle = "24h, 7d " + moneyOrDash(a.Usage7D.CostUSD, a.Usage7D.Partial)
		}
	}
	signedOut, limited := false, false
	var pools []pool
	var observed, lastOK *time.Time
	if reads.quotaFail == nil {
		for _, q := range reads.quota.Accounts {
			if q.AccountID != a.AccountID {
				continue
			}
			signedOut = q.State == contract.QuotaAccountStateSignedOut
			lastOK = parseTime(q.LastSuccessAt)
			for _, pool := range q.Pools {
				p := poolViewOf(pool, now, lastOK)
				pools = append(pools, p)
				if p.observed != nil && (observed == nil || p.observed.After(*observed)) {
					observed = p.observed
				}
			}
		}
		limited = len(pools) > 0 && !slices.ContainsFunc(pools, func(p pool) bool { return p.blocked == nil })
	}
	switch {
	case signedOut:
		v.Class, v.State = "signed-out", "signed out"
	case a.SwitchedOff:
		v.Class, v.State = "off", "off"
	case limited:
		v.Class, v.State = "limit", "limited"
	case slices.ContainsFunc(reads.queue.StageRuns, func(r contract.QueueStageRunsElem) bool {
		return holdsAgentSlot(r) && r.Route != nil && r.Route.AccountID == a.AccountID
	}):
		v.Class, v.State = "working", "working"
	default:
		v.Class, v.State = "available", "available"
	}
	if rank(v) == rankOff {
		return v
	}
	if reads.quotaFail != nil {
		v.Note = "quota unknown"
		return v
	}
	v.reading, v.back = accountReading(pools, limited, noReading(lastOK, observed, now), now)
	for _, p := range pools {
		if p.view.reading != v.reading {
			v.Pools = append(v.Pools, p.view)
		}
	}
	return v
}

// accountReading is the account's reading among its pools': from the blocked ones while every pool is blocked
// (until the earliest end, which is also returned), else from the ones not blocked; the most constraining window
// wins. With no window to show it is the note.
func accountReading(pools []pool, limited bool, note string, now time.Time) (reading, time.Time) {
	var pick *pool
	var back time.Time
	for i, p := range pools {
		if limited && (back.IsZero() || p.blocked.Before(back)) {
			back = *p.blocked
		}
		if (p.blocked != nil) == limited && p.best != nil && (pick == nil || usedShare(*p.best) > usedShare(*pick.best)) {
			pick = &pools[i]
		}
	}
	var r reading
	switch {
	case pick != nil:
		r = pick.view.reading
	case !limited:
		r.Note = note
	}
	if limited {
		r.Until = clockOf(back, now)
	}
	return r, back
}

// noReading is what an account or pool with no window to show says: "last ok" with the age of its last success
// when nothing observed since contradicts it (a success reports no usage), else "no data" with the age of what it
// last reported.
func noReading(lastOK, observed *time.Time, now time.Time) string {
	switch {
	case lastOK != nil && (observed == nil || lastOK.After(*observed)):
		return "last ok " + relative(now, *lastOK)
	case observed != nil:
		return "no data · " + relative(now, *observed)
	}
	return "no data"
}

// pool is what one pool's windows say: its line, the window that constrains it most, when its block ends and when
// it was last observed.
type pool struct {
	view     poolView
	best     *contract.QuotaWindow
	blocked  *time.Time
	observed *time.Time
}

// poolViewOf is the line of one pool: its most constraining window not yet reset as a bar with its percent and
// reset, the others as "window pct", the age when that window is stale, and the note when no window holds. A block
// whose end has passed is no block: this is the one place that decides it. A window that does not apply has no
// share and shows none, never 0 %.
func poolViewOf(q contract.QuotaPool, now time.Time, lastOK *time.Time) pool {
	p := pool{view: poolView{Name: string(q.Pool)}}
	if at := parseTime(q.BlockedUntil); at != nil && at.After(now) {
		p.blocked = at
		p.view.Class, p.view.Until = "limit", clockOf(*at, now)
	}
	for i, w := range q.Windows {
		if at := parseTime(&w.ObservedAt); at != nil && (p.observed == nil || at.After(*p.observed)) {
			p.observed = at
		}
		if reset := parseTime(w.ResetsAt); w.UsedPct != nil && (reset == nil || reset.After(now)) &&
			(p.best == nil || usedShare(w) > usedShare(*p.best)) {
			p.best = &q.Windows[i]
		}
	}
	if p.best == nil {
		if p.blocked == nil {
			p.view.Note = noReading(lastOK, p.observed, now)
		}
		return p
	}
	p.view.Percent = string(*p.best.UsedPct)
	if reset := parseTime(p.best.ResetsAt); reset != nil && p.blocked == nil {
		p.view.Reset = "resets " + relative(now, *reset)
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
