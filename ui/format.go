package ui

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// stamp renders a timestamp relative to now on the screen, with the UTC
// value kept for the row's title attribute (empty title for an absent one).
func stamp(now time.Time, ts contract.Timestamp) (text, title string) {
	if ts == "" {
		return "", ""
	}
	at, err := time.Parse(time.RFC3339Nano, string(ts))
	if err != nil {
		return string(ts), ""
	}
	return relative(now, at), string(ts)
}

// stampPtr is stamp for a nullable timestamp.
func stampPtr(now time.Time, ts *contract.Timestamp) (text, title string) {
	if ts == nil {
		return "", ""
	}
	return stamp(now, *ts)
}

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

// cost renders usage so far as money: empty while there is none, "$0.00" for
// a zero sum, a "~" prefix while it is partial.
func cost(u *contract.Usage) string {
	if u == nil {
		return ""
	}
	raw := "0"
	if u.CostUSD != nil {
		raw = string(*u.CostUSD)
	}
	text := dollars(raw)
	if u.Partial {
		return "~" + text
	}
	return text
}

// dollars renders a decimal USD amount with a "$" sign and exactly two
// decimal digits, rounded half away from zero, so the owner never reads a
// bare number as money.
func dollars(raw string) string {
	return "$" + twoDecimals(raw)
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

// screenWait renders a row's wait: its first wait's text, relative to now,
// with every wait's absolute text in the title, so the row stays one line
// wide whatever its count of waits.
func screenWait(now time.Time, waits []contract.Wait) waitItem {
	if len(waits) == 0 {
		return waitItem{}
	}
	text, _ := renderWait(waits[0]).Relative(now)
	titles := make([]string, len(waits))
	for i, w := range waits {
		titles[i] = renderWait(w).Absolute()
	}
	return waitItem{Text: text, Title: strings.Join(titles, "; ")}
}

func itoa(n int) string { return strconv.Itoa(n) }
