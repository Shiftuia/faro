package step12_test

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Task 78203: a generic block (a rejection that names no window: the `limit` row a limit failure or a probe stores,
// with no share) is not a window. While it holds it is the account's or pool's status, "limited until" its end, with
// one full bar in the limit colour in the windows column; once its end has passed it is not shown at all, never as a
// "limit 0% reset" window. An account shows only the windows it reported. Every window of every row, the block's
// bar included, sits on a line of its own in the one right-hand windows column.

// genericBlock is one row of the windows fixture that holds a generic block still ahead: the row (an account row or
// a pool sub-row), the windows it reported with their shares, and the block's end.
type genericBlock struct {
	what    string
	row     string
	windows cliWindows
	end     string
}

// TestUIAGenericBlockThatHoldsIsTheStatusAndOneFullBar pins AC-1's block that holds: codex-hit (the block alone),
// codex-live (the block beside its 5h and week windows) and agy-hit's gemini pool read "limited until" the block's
// end in their status; their windows column holds every window they reported with its own share and one more bar,
// full, with no percent and "until" the end's local time; no window reads "limit". agy-hit, whose 3p pool is not
// blocked, stays available.
func TestUIAGenericBlockThatHoldsIsTheStatusAndOneFullBar(t *testing.T) {
	_, body := windowsFixture(t)
	gemini, _ := uiPoolLine(t, body, "agy-hit", "gemini")
	for _, b := range []genericBlock{
		{"codex-hit", uiAccountRow(t, body, "codex-hit"), cliWindows{account: "codex-hit"}, plus(windowsRead + time.Hour)},
		{"codex-live", uiAccountRow(t, body, "codex-live"), cliWindows{"codex-live", []string{"5h", "week"},
			[]float64{35, 60}, [][]string{{"35%", "resets in 3h"}, {"60%", "resets in 4d"}}}, plus(windowsRead + 50*time.Minute)},
		{"agy-hit gemini", gemini, cliWindows{account: "agy-hit gemini"}, plus(windowsRead + 2*time.Hour)},
	} {
		if state := rowState(t, b.row); !strings.HasPrefix(state, wordLimited+" ") {
			t.Errorf("%s, blocked until %s, reads %q, want %q and its time", b.what, b.end, state, wordLimited)
		} else {
			localTime(t, withClass(b.row, "state")[0], b.end)
		}
		if slices.Contains(rowWords(b.row), "limit") {
			t.Errorf("%s names the generic block as a window %q: %q", b.what, "limit", visible(b.row))
		}
		var reported, bars []shownWindow
		for _, w := range windowsOf(t, b.row) {
			if strings.Contains(w.text, "until") {
				bars = append(bars, w)
			} else {
				reported = append(reported, w)
			}
		}
		wantWindows(t, b.windows, reported)
		if len(bars) != 1 {
			t.Errorf("%s shows %d bars until the block's end, want one: %q", b.what, len(bars), visible(b.row))
			continue
		}
		if bars[0].pct != 100 {
			t.Errorf("%s's block bar is at %v%%, want full", b.what, bars[0].pct)
		}
		if slices.Contains(strings.Fields(bars[0].text), "limit") || strings.Contains(bars[0].text, "%") {
			t.Errorf("%s's block bar reads %q: a window's name or a percent, yet a generic block has neither", b.what, bars[0].text)
		}
		localTime(t, bars[0].markup, b.end)
	}
	want(t, rowState(t, uiAccountRow(t, body, "agy-hit")), wordAvailable)
	thirdParty, _ := uiPoolLine(t, body, "agy-hit", "3p")
	wantWindows(t, cliWindows{"agy-hit 3p", []string{"5h", "week"}, []float64{10, 20}, [][]string{{"10%"}, {"20%"}}},
		windowsOf(t, thirdParty))
	hides(t, visible(thirdParty), "limited", "until")
}

// TestUIAGenericBlockThatPassedIsNotShown pins AC-1's passed block (codex-vpbobrova's third row): codex-passed, whose
// generic block ended five minutes before the read, reads available and shows its 5h and week windows only, no third
// "limit 0% reset" row; codex-gone, whose only stored row is a passed generic block, reads available and shows no
// window and no bar at all.
func TestUIAGenericBlockThatPassedIsNotShown(t *testing.T) {
	_, body := windowsFixture(t)
	passed := uiAccountRow(t, body, "codex-passed")
	want(t, rowState(t, passed), wordAvailable)
	wantWindows(t, cliWindows{"codex-passed", []string{"5h", "week"}, []float64{30, 50},
		[][]string{{"30%", "resets in 2h"}, {"50%", "resets in 5d"}}}, windowsOf(t, passed))
	gone := uiAccountRow(t, body, "codex-gone")
	want(t, rowState(t, gone), wordAvailable)
	if ws := windowsOf(t, gone); len(ws) != 0 {
		t.Errorf("codex-gone, with only a passed generic block, shows windows %q", labelsOf(ws))
	}
	for account, row := range map[string]string{"codex-passed": passed, "codex-gone": gone} {
		words := strings.Fields(visible(row))
		for _, word := range []string{"limit", "0%", "reset", "until", "limited"} {
			if slices.Contains(words, word) || slices.Contains(rowWords(row), word) {
				t.Errorf("%s shows %q for a generic block that passed: %q", account, word, visible(row))
			}
		}
	}
}

// TestUIEveryWindowSitsOnALineOfItsOwnInTheWindowsColumnOnADesktop pins AC-1's column at a 1280 px viewport: on
// every account row and pool sub-row each window, a generic block's bar included, sits on a line of its own in the
// row's last cell, the windows column, never side by side where the first of three lands in a middle column. The
// fixture holds rows of three windows (labels-a, reset-a) and of two windows and a block's bar (codex-live).
func TestUIEveryWindowSitsOnALineOfItsOwnInTheWindowsColumnOnADesktop(t *testing.T) {
	f, body := windowsFixture(t)
	rules := rulesAt(get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String(), 1280)
	all := tokens(body)
	for _, account := range []string{"labels-a", "reset-a", "codex-live"} {
		if n := len(withClass(uiAccountRow(t, body, account), "win")); n != 3 {
			t.Errorf("%s shows %d windows, want three on one row for this check", account, n)
		}
	}
	block := byID(t, body, "accounts")
	for _, row := range append(withClass(block, "account"), withClass(block, "pool")...) {
		cells := children(row)
		if len(withClass(row, "win")) == 0 || len(cells) == 0 {
			continue
		}
		pos := strings.Index(body, row)
		cell := cells[len(cells)-1]
		cellAt := pos + strings.LastIndex(row, cell)
		for _, w := range withClass(cell, "win") {
			if !fullLine(rules, all, body, cellAt+strings.Index(cell, w), cellAt) {
				t.Errorf("at 1280 px the window %q of %q does not sit on a line of its own in the windows column",
					spaced(visible(w)), spaced(visible(row)))
			}
		}
	}
}
