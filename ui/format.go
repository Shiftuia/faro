package ui

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// asOf renders a timestamp relative to now, clamped to now whenever it is
// later. The screen reads its sources one after the other, so a stamp after
// the queue's own instant is only the gap between the reads, never news from
// the future.
func asOf(now time.Time, ts contract.Timestamp) (text, title string) {
	if ts == "" {
		return "", ""
	}
	at, err := time.Parse(time.RFC3339Nano, string(ts))
	if err != nil {
		return string(ts), ""
	}
	if at.After(now) {
		at = now
	}
	return relative(now, at), string(ts)
}

func absolutePtr(ts *contract.Timestamp) string {
	if ts == nil {
		return ""
	}
	return string(*ts)
}

// dash is shown for a text cell with nothing to say: a queued task with no
// wait, a closed task with no delivery ref.
const dash = "—"

// tierText is a task's tier as the screen shows it, dash when none is set.
func tierText(tier contract.Tier) string {
	if tier == "" {
		return dash
	}
	return string(tier)
}

// dollarDash is "—": never a bare zero for a cost the read API did not
// report.
const dollarDash = dash

// isZeroDecimal reports whether raw is an exact decimal equal to zero.
func isZeroDecimal(raw string) bool {
	r, ok := new(big.Rat).SetString(raw)
	return ok && r.Sign() == 0
}

// spendNote says what an account's or the strip's dollar figure is: the tokens at API prices, which a subscription
// does not charge per run.
const spendNote = "API-price estimate, not a bill: subscription use costs nothing per run"

// moneyOrDash is the one producer of money text: "—" for a nil cost, since
// an unreported cost is never a free $0.00; otherwise a dollar sign and two
// decimals, "~" prefixed while the sum is partial. Every rendered cost on
// the screen, a run's, a task's or an account's, goes through it.
func moneyOrDash(costUSD *contract.Decimal, partial bool) string {
	if costUSD == nil {
		return dollarDash
	}
	prefix := ""
	if partial {
		prefix = "~"
	}
	return prefix + "$" + twoDecimals(string(*costUSD))
}

// estimateCost renders a list-price estimate: "—" while no part was priced, a ">=" prefix while the true figure
// may be higher.
func estimateCost(e contract.CostEstimate) string {
	text := moneyOrDash(e.USD, false)
	if e.USD != nil && e.LowerBound {
		return ">=" + text
	}
	return text
}

// unpricedNames lists each model an estimate could not price with why, so an unknown name is shown, never guessed.
func unpricedNames(e contract.CostEstimate) string {
	parts := make([]string, len(e.Unpriced))
	for i, m := range e.Unpriced {
		parts[i] = string(m.Name) + " " + string(m.Reason)
	}
	return strings.Join(parts, ", ")
}

// runCost renders a run's usage so far: "—" while the run has none.
func runCost(u *contract.Usage) string {
	if u == nil {
		return dollarDash
	}
	return moneyOrDash(u.CostUSD, u.Partial)
}

// taskCost renders a task's total usage.
func taskCost(u contract.Usage) string { return moneyOrDash(u.CostUSD, u.Partial) }

// costValue is a usage's cost as the plain decimal a column sorts by; empty
// when the read reported none, so "—" sorts last.
func costValue(u *contract.Usage) string {
	if u == nil || u.CostUSD == nil {
		return ""
	}
	return string(*u.CostUSD)
}

// twoDecimals is raw, an exact decimal, rendered to exactly two fractional
// digits.
func twoDecimals(raw string) string {
	r, ok := new(big.Rat).SetString(raw)
	if !ok {
		return raw
	}
	scaled := new(big.Rat).Mul(r, big.NewRat(100, 1))
	cents := roundHalfAway(scaled)
	neg := cents.Sign() < 0
	if neg {
		cents.Neg(cents)
	}
	whole := new(big.Int).Div(cents, big.NewInt(100))
	frac := new(big.Int).Mod(cents, big.NewInt(100))
	sign := ""
	if neg {
		sign = "-"
	}
	return fmt.Sprintf("%s%s.%02d", sign, whole, frac.Int64())
}

// roundHalfAway rounds r to the nearest integer, ties away from zero.
func roundHalfAway(r *big.Rat) *big.Int {
	num, den := r.Num(), r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() != 0 && new(big.Int).Mul(new(big.Int).Abs(rem), big.NewInt(2)).Cmp(den) >= 0 {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	return q
}

// sumDecimals adds exact decimal literals; a malformed one counts as zero,
// which cannot happen for a server-reported sum.
func sumDecimals(raw []string) string {
	sum := new(big.Rat)
	for _, s := range raw {
		if r, ok := new(big.Rat).SetString(s); ok {
			sum.Add(sum, r)
		}
	}
	return sum.RatString()
}

// shortDuration renders a span of seconds the way Finished shows it: the
// coarsest unit that keeps the number small, never negative.
func shortDuration(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	return roughDuration(time.Duration(seconds) * time.Second)
}

// runningFor is how long a live run has run: now minus its since, which is
// its start. The read's running_s is only settled when a run ends, so it is
// the fallback for an unparsable since alone.
func runningFor(run contract.QueueStageRunsElem, now time.Time) string {
	at, err := time.Parse(time.RFC3339Nano, string(run.Since))
	if err != nil {
		return shortDuration(run.RunningS)
	}
	return shortDuration(int(now.Sub(at) / time.Second))
}

// elapsedSeconds is whole seconds from one timestamp to a later one; ok is
// false for an unparsable pair.
func elapsedSeconds(from, to contract.Timestamp) (int, bool) {
	a, err1 := time.Parse(time.RFC3339Nano, string(from))
	b, err2 := time.Parse(time.RFC3339Nano, string(to))
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return int(b.Sub(a) / time.Second), true
}

// timeOf is a timestamp as the task page shows it: the local hour and
// minute, the date too when it is not on now's local day, the full value as
// its title and how long ago it was.
func timeOf(ts contract.Timestamp, now time.Time) timeCell {
	at, err := time.Parse(time.RFC3339Nano, string(ts))
	if err != nil {
		return timeCell{Text: string(ts)}
	}
	cell := clockOf(at, now)
	cell.Title = string(ts)
	return cell
}

// clockOf is an instant as timeOf shows it. The layout rule (the hour and minute, the date too off now's day)
// is repeated by faro.js's localizeTimes in the viewer's zone; this text is the fallback without it.
func clockOf(at, now time.Time) timeCell {
	local, today := at.Local(), now.Local()
	layout := "15:04"
	switch {
	case local.Year() != today.Year():
		layout = "Jan 2 2006 15:04"
	case local.YearDay() != today.YearDay():
		layout = "Jan 2 15:04"
	}
	return timeCell{Text: local.Format(layout), Title: at.Format(time.RFC3339Nano), Hint: relative(now, at)}
}

// exactDuration is a span of seconds to the second while it is under an
// hour, then hours and minutes: "40s", "2m 41s", "1h 5m".
func exactDuration(seconds int) string {
	m, s := seconds/60, seconds%60
	switch {
	case seconds >= 3600:
		return fmt.Sprintf("%dh %dm", seconds/3600, seconds%3600/60)
	case m == 0:
		return fmt.Sprintf("%ds", s)
	case s == 0:
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm %ds", m, s)
}

func itoa(n int) string { return strconv.Itoa(n) }

func shortSHA(sha contract.GitSHA) string {
	s := string(sha)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// splitRef splits a delivery ref "<path>@<commit>" at its last "@": the
// path with a "refs/heads/" prefix dropped, and the commit's first 8 hex
// digits.
func splitRef(ref string) (path, shortCommit string) {
	at := strings.LastIndexByte(ref, '@')
	if at < 0 {
		return ref, ""
	}
	path = strings.TrimPrefix(ref[:at], "refs/heads/")
	commit := ref[at+1:]
	if len(commit) > 8 {
		commit = commit[:8]
	}
	return path, commit
}
