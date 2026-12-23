package ui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
)

// spans are the window spans the screen names, shortest first; a quota name starting with one of a span's names reads
// as its label, and the windows of a row go in this order. A new span is one entry.
var spans = []struct {
	label string
	names []string
}{
	{"5h", []string{"five_hour", "5h"}},
	{"week", []string{"seven_day", "weekly"}},
}

// windowName is how a quota name reads: its label in words, the rank of its span (0 for an unknown span, which goes
// first) and whether it is a qualified window of that span ("Opus week") rather than the plain one.
type windowName struct {
	label     string
	span      int
	qualified bool
}

// windowNameOf reads a quota name: the span at its start is mapped to its label and the tokens after it are
// capitalised before it, so no raw window id is ever shown. An unknown name is its tokens joined by spaces.
func windowNameOf(name string) windowName {
	tokens := strings.Split(name, "_")
	for i, s := range spans {
		for n := min(2, len(tokens)); n > 0; n-- {
			if !slices.Contains(s.names, strings.Join(tokens[:n], "_")) {
				continue
			}
			words := make([]string, 0, len(tokens))
			for _, t := range tokens[n:] {
				words = append(words, strings.ToUpper(t[:min(1, len(t))])+t[min(1, len(t)):])
			}
			return windowName{label: strings.Join(append(words, s.label), " "), span: i + 1, qualified: len(words) > 0}
		}
	}
	return windowName{label: strings.Join(tokens, " ")}
}

// Bar bands are the one colour rule of every window bar, whatever the CLI, by the share used: calm (no band) below
// warnFromPct, warn from there, bad from badFromPct. A blocked window is a full bar, so it is bad.
const (
	bandWarn = "warn"
	bandBad  = "bad"

	warnFromPct = 70
	badFromPct  = 90
)

// windowView is one limit window as a small bar: Value is the meter's value, Percent the used share it says (empty
// when none is reported), Reset the text for when it resets, Until the end of a block and Age how old a stale
// reading is. Class is "limit" for a blocked window, else empty; Band is the colour band of its bar, empty when calm.
type windowView struct {
	Label, Class, Band, Value, Percent, Reset, Age string
	Until                                          timeCell
}

// bandOf is the colour band of a bar by its value, the share used.
func bandOf(value string) string {
	used, err := strconv.ParseFloat(value, 64)
	switch {
	case err != nil || used < warnFromPct:
		return ""
	case used < badFromPct:
		return bandWarn
	}
	return bandBad
}

// windowViewOf is the one rule for whether a window shows and how it reads, first match wins: a blocked window is a
// full bar until its end; one whose reset has passed shows as reset at 0 % whatever it said; one with a reported
// share shows it; any other has nothing to show and is not drawn, never as 0 %. The block rule is the engine's
// (a rejection that still holds), the end checked against this screen's clock.
func windowViewOf(w contract.QuotaWindow, now time.Time) (windowView, bool) {
	v, ok := readWindow(w, now)
	if ok {
		v.Band = bandOf(v.Value)
	}
	return v, ok
}

// readWindow is the reading of one window, before its band is set.
func readWindow(w contract.QuotaWindow, now time.Time) (windowView, bool) {
	reset := parseTime(w.ResetsAt)
	if quota.IsGenericBlock(w) {
		// A generic block is never a window: while it holds it is a nameless full bar until its end; once passed it is nothing.
		if w.Freshness != contract.QuotaWindowFreshnessUnknown && reset != nil && reset.After(now) {
			return windowView{Class: "limit", Value: "100", Until: clockOf(*reset, now)}, true
		}
		return windowView{}, false
	}
	v := windowView{Label: windowNameOf(string(w.Window)).label}
	if w.UsedPct != nil {
		v.Percent = string(*w.UsedPct)
	}
	switch {
	case w.Status != nil && *w.Status == contract.LimitWindowStatusRejected &&
		w.Freshness != contract.QuotaWindowFreshnessUnknown && reset != nil && reset.After(now):
		v.Class, v.Value, v.Until = "limit", "100", clockOf(*reset, now)
	case reset != nil && !reset.After(now):
		v.Value, v.Percent, v.Reset = "0", "0", "reset"
	case w.UsedPct != nil:
		v.Value = v.Percent
		if reset != nil {
			v.Reset = "resets " + relative(now, *reset)
		}
		if w.Freshness == contract.QuotaWindowFreshnessStale {
			v.Age = relative(now, now.Add(-time.Duration(w.AgeS)*time.Second))
		}
	default:
		return windowView{}, false
	}
	return v, true
}

// windowViewsOf are the windows of a pool that show, shortest span first, a qualified window before the plain one
// of its span, the rest in the order read.
func windowViewsOf(windows []contract.QuotaWindow, now time.Time) []windowView {
	type shown struct {
		view windowView
		name windowName
	}
	var all []shown
	for _, w := range windows {
		if v, ok := windowViewOf(w, now); ok {
			all = append(all, shown{v, windowNameOf(string(w.Window))})
		}
	}
	slices.SortStableFunc(all, func(a, b shown) int {
		if a.name.span != b.name.span {
			return a.name.span - b.name.span
		}
		switch {
		case a.name.qualified == b.name.qualified:
			return 0
		case a.name.qualified:
			return -1
		}
		return 1
	})
	out := make([]windowView, len(all))
	for i, s := range all {
		out[i] = s.view
	}
	return out
}
