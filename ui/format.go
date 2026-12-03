package ui

import (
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

// absolute is a timestamp as the task page shows it: the UTC value outright.
func absolute(ts contract.Timestamp) string { return string(ts) }

func absolutePtr(ts *contract.Timestamp) string {
	if ts == nil {
		return ""
	}
	return string(*ts)
}

// cost renders usage so far: empty while there is none, "0" for a zero sum, a
// "~" prefix while it is partial.
func cost(u *contract.Usage) string {
	if u == nil {
		return ""
	}
	text := "0"
	if u.CostUSD != nil {
		text = string(*u.CostUSD)
	}
	if u.Partial {
		return "~" + text
	}
	return text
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
