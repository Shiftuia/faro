package ui

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// asOf renders the page's own "as of": the health check's timestamp
// relative to now, clamped to now whenever it is later. The screen reads
// health after the queue, so a health check after the queue's own instant is
// only the gap between the two reads, never news from the future.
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

// absolute is a timestamp as the task page shows it: the UTC value outright.
func absolute(ts contract.Timestamp) string { return string(ts) }

func absolutePtr(ts *contract.Timestamp) string {
	if ts == nil {
		return ""
	}
	return string(*ts)
}

// dash is shown for a text cell with nothing to say: a queued task with no
// wait, a closed task with no delivery ref.
const dash = "—"

// dollarDash is "—": never a bare zero for a cost the read API did not
// report.
const dollarDash = dash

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

// runCost renders a run's usage so far: "—" while the run has none.
func runCost(u *contract.Usage) string {
	if u == nil {
		return dollarDash
	}
	return moneyOrDash(u.CostUSD, u.Partial)
}

// taskCost renders a task's total usage.
func taskCost(u contract.Usage) string { return moneyOrDash(u.CostUSD, u.Partial) }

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

// shortDuration renders a span of seconds the way Recent shows it: the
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
