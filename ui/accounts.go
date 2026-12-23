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

// accountViewOf is the account's row and, when it has more than one pool, the sub-row of each: the switch, spend and
// running runs from the queue read, its windows from the quota read. The status word is one precedence: signed out,
// off, limited (every pool is blocked), working (a run holding an agent slot is routed to it), else available. A
// block is a limit only while it holds (poolViewOf decides, once). One pool's windows sit on the account's own row,
// whose pool name is never shown; several pools each get a sub-row, always.
func accountViewOf(a contract.QueueAccount, reads screenReads, now time.Time) accountView {
	v := accountView{ID: string(a.AccountID), CLI: string(a.CLI)}
	if a.Usage24H.CostUSD != nil && !isZeroDecimal(string(*a.Usage24H.CostUSD)) {
		v.Spend = moneyOrDash(a.Usage24H.CostUSD, a.Usage24H.Partial)
		v.SpendTitle = spendNote
		if a.Usage7D.CostUSD != nil {
			v.SpendTitle += " (24h, 7d " + moneyOrDash(a.Usage7D.CostUSD, a.Usage7D.Partial) + ")"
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
	if limited {
		for _, p := range pools {
			if v.back.IsZero() || p.blocked.Before(v.back) {
				v.back = *p.blocked
			}
		}
		v.Until = clockOf(v.back, now)
	}
	switch len(pools) {
	case 0:
		v.Note = noReading(lastOK, observed, now)
	case 1:
		v.Windows, v.Note = pools[0].view.Windows, pools[0].view.Note
	default:
		for _, p := range pools {
			v.Pools = append(v.Pools, p.view)
		}
	}
	return v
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

// pool is what one pool says: its sub-row, when its block ends and when it was last observed.
type pool struct {
	view     poolView
	blocked  *time.Time
	observed *time.Time
}

// poolViewOf is the sub-row of one pool: its windows that show, the end of its block while one holds, and the note
// when no window shows. A block whose end has passed is no block: this is the one place that decides it.
func poolViewOf(q contract.QuotaPool, now time.Time, lastOK *time.Time) pool {
	p := pool{view: poolView{Name: string(q.Pool), Windows: windowViewsOf(q.Windows, now)}}
	if at := parseTime(q.BlockedUntil); at != nil && at.After(now) {
		p.blocked = at
		p.view.Class, p.view.Until = "limit", clockOf(*at, now)
	}
	for _, w := range q.Windows {
		if at := parseTime(&w.ObservedAt); at != nil && (p.observed == nil || at.After(*p.observed)) {
			p.observed = at
		}
	}
	if len(p.view.Windows) == 0 && p.blocked == nil {
		p.view.Note = noReading(lastOK, p.observed, now)
	}
	return p
}
