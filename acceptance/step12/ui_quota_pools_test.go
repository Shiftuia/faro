package step12_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
)

// Task 58870 (AC-3), as task 74008 shapes it: a pool's line sits under its account's row only when it reads differently
// from the row (pool name, most constraining window not yet reset as a bar with percent and "resets in", other windows
// as `window pct`, the stale age, "no data" when no window holds, red "limited until HH:MM" while blocked). The row is
// limited only when every pool with windows is blocked, and then reads the blocked pools; otherwise its bar is the most
// constraining window among the pools that are not blocked, so an exhausted agy gemini pool neither marks the account
// nor puts its 100% on a row whose 3p pool still works.

// accountTail is the HTML slice in #accounts after account's .account row and before the next .account row.
func accountTail(t *testing.T, body, account string) (string, int) {
	t.Helper()
	section := byID(t, body, "accounts")
	secStart := strings.Index(body, section)
	rows := accountRows(t, body)
	for i, row := range rows {
		if !slices.Contains(rowWords(row), account) {
			continue
		}
		start := strings.Index(section, row) + len(row)
		end := len(section)
		if i+1 < len(rows) {
			end = strings.Index(section[start:], rows[i+1]) + start
		}
		return section[start:end], secStart + start
	}
	t.Fatalf("account %s not found in #accounts", account)
	return "", 0
}

// uiPoolLine finds the smallest block element (p, li, div) in account's pool tail that names pool.
func uiPoolLine(t *testing.T, body, account, pool string) (string, int) {
	t.Helper()
	tail, base := accountTail(t, body, account)
	all := tokens(tail)
	best, bestAt := "", -1
	for _, k := range all {
		if k.closing || (k.name != "p" && k.name != "li" && k.name != "div") {
			continue
		}
		el := outer(tail, all, k)
		if !slices.Contains(rowWords(el), pool) {
			continue
		}
		if best == "" || len(el) < len(best) {
			best, bestAt = el, base+k.start
		}
	}
	if best == "" {
		t.Fatalf("account %s has no pool line naming %q under its row:\n%s", account, pool, tail)
	}
	return best, bestAt
}

// hasRed reports whether any opening tag in fragment at byte offset at in body styles color/background with --bad.
func hasRed(rules []cssRule, all []htmlTag, body, fragment string, at int) bool {
	for _, k := range tokens(fragment) {
		if k.closing {
			continue
		}
		for _, prop := range []string{"color", "background", "background-color"} {
			if slices.ContainsFunc(styled(rules, all, body, at+k.start, prop), func(v string) bool {
				return strings.Contains(v, "--bad")
			}) {
				return true
			}
		}
	}
	return false
}

// uiProbeFixture seeds three agy accounts via ProbeUsage: agy-varya fresh (gemini blocked 100% + disabled 5h,
// 3p allowed 17.3% + 5h 0%), agy-dima stale (both pools blocked), and agy-off reset-passed (unknown).
func uiProbeFixture(t *testing.T, readAt, gemReset, tpReset string) (*fixture, http.Handler) {
	t.Helper()
	f := usageProbeRouting(t, 60)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	post(t, w, "/v1/switches", switchBody("off-agy-off", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	gem, tp := "gemini", "3p"
	rej, ok := contract.LimitWindowStatusRejected, contract.LimitWindowStatusAllowed
	pct100, pct40 := contract.Decimal("100"), contract.Decimal("40")
	gr, pr := contract.Timestamp(gemReset), contract.Timestamp(plus(30*time.Minute))

	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": agyProbeWindows(gemReset, tpReset),
		"agy-dima": {
			{Pool: &gem, Window: "weekly", Status: &rej, UsedPct: &pct100, ResetsAt: &gr},
			{Pool: &tp, Window: "weekly", Status: &rej, UsedPct: &pct100, ResetsAt: &gr},
		},
		"agy-off": {
			{Pool: &gem, Window: "weekly", Status: &ok, UsedPct: &pct40, ResetsAt: &pr},
		},
	}}})

	must(t, e.ProbeUsage(t.Context()))
	post(t, w, "/v1/switches", switchBody("on-agy-off", "account_off", 0, "agy-off", "test"), 200)
	now = instant(plus(10 * time.Minute))
	must(t, e.ProbeUsage(t.Context()))

	now = instant(plus(2*time.Hour - 10*time.Minute))
	post(t, w, "/v1/switches", switchBody("off-dima-2", "account_off", 1, "agy-dima", "hold"), 200)
	post(t, w, "/v1/switches", switchBody("off-off-2", "account_off", 1, "agy-off", "hold"), 200)
	must(t, e.ProbeUsage(t.Context()))
	post(t, w, "/v1/switches", switchBody("on-dima-2", "account_off", 0, "agy-dima", "back"), 200)
	post(t, w, "/v1/switches", switchBody("on-off-2", "account_off", 0, "agy-off", "back"), 200)
	return f, f.screen(at(readAt))
}

// poolLines are the pool lines under account's row.
func poolLines(t *testing.T, body, account string) []string {
	t.Helper()
	tail, _ := accountTail(t, body, account)
	return withClass(tail, "pool")
}

// AC-3: an agy account with two probe pools (gemini blocked at 100% with disabled 5h, 3p allowed at 17.3% with 5h at
// 0%) reads available with the 3p bar at 17.3%, never the gemini 100%; the blocked gemini pool, which reads differently,
// gets its own red "limited until" line, and the 3p pool, which reads like the row, none. An account whose every pool
// is blocked reads limited until the earliest end with its stale age, and no pool line repeats it. A pool whose window
// reset passed reads no data, never "unknown".
func TestUIQuotaShowsAPoolLineOnlyWhereItDiffersFromTheAccount(t *testing.T) {
	readAt, gemReset, tpReset := plus(2*time.Hour), plus(5*24*time.Hour), plus(5*time.Hour)
	_, screen := uiProbeFixture(t, readAt, gemReset, tpReset)
	body := page(t, screen, "/ui/", http.StatusOK)
	rules := cssRules(get(t, screen, "/ui/static/faro.css", token).Body.String())
	all := tokens(body)

	varya := uiAccountRow(t, body, "agy-varya")
	want(t, rowState(t, varya), wordAvailable)
	shows(t, visible(varya), "17.3%", "resets in 3h")
	hides(t, visible(varya), "limit", "100%", "0%")
	if pct, bar := barPercent(t, varya); !bar || pct != 17.3 {
		t.Errorf("agy-varya row bar = (%v, %v), want (17.3, true), the usable 3p pool: %s", pct, bar, varya)
	}
	if hasRed(rules, all, body, varya, strings.Index(body, varya)) {
		t.Errorf("the row of an account that can still work is drawn in red: %s", varya)
	}
	lines := poolLines(t, body, "agy-varya")
	if len(lines) != 1 {
		t.Fatalf("agy-varya shows %d pool lines, want only the blocked gemini one:\n%q", len(lines), lines)
	}
	gemLine, gemAt := uiPoolLine(t, body, "agy-varya", "gemini")
	gemText := visible(gemLine)
	shows(t, gemText, "gemini", "100%", "limited until")
	hides(t, gemText, "5h", "limit reached") // disabled 5h must not appear as a limiting or 0% window
	if slices.Contains(strings.Fields(gemText), "0%") {
		t.Errorf("disabled 5h rendered a 0%% token in gemini pool line: %q", gemText)
	}
	localTime(t, gemLine, gemReset)
	if pct, bar := barPercent(t, gemLine); !bar || pct != 100 {
		t.Errorf("gemini pool bar = (%v, %v), want (100, true): %s", pct, bar, gemLine)
	}
	if !hasRed(rules, all, body, gemLine, gemAt) {
		t.Errorf("blocked gemini pool line is not drawn in red (--bad): %s", gemLine)
	}

	dima := uiAccountRow(t, body, "agy-dima")
	state := rowState(t, dima)
	if !strings.HasPrefix(state, wordLimited+" ") {
		t.Errorf("agy-dima, every pool blocked, reads %q, want %q and its time", state, wordLimited)
	}
	localTime(t, withClass(dima, "state")[0], gemReset)
	shows(t, visible(dima), "2h ago")
	if lines := poolLines(t, body, "agy-dima"); len(lines) != 0 {
		t.Errorf("agy-dima's pools read like its row, yet %d pool lines repeat it:\n%q", len(lines), lines)
	}

	offRow := uiAccountRow(t, body, "agy-off")
	want(t, rowState(t, offRow), wordAvailable)
	shows(t, visible(offRow), "no data")
	hides(t, visible(byID(t, body, "accounts")), "unknown")
}

// AC-2: a pool whose block ended a minute before the read is no limit: neither its line, if it has one, nor its
// account says limited or until, whether the account has another usable pool (agy-varya) or none (agy-dima).
func TestUIQuotaAPoolBlockThatEndedIsNoLimit(t *testing.T) {
	readAt := plus(2 * time.Hour)
	_, screen := uiProbeFixture(t, readAt, plus(2*time.Hour-time.Minute), plus(5*time.Hour))
	body := page(t, screen, "/ui/", http.StatusOK)
	for _, account := range []string{"agy-varya", "agy-dima"} {
		row := uiAccountRow(t, body, account)
		tail, _ := accountTail(t, body, account)
		if state := rowState(t, row); state != wordAvailable {
			t.Errorf("%s, whose blocks ended a minute ago, reads %q, want %q", account, state, wordAvailable)
		}
		hides(t, visible(row+tail), "limit", "until")
	}
}
