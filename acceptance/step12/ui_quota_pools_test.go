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

// Task 58870 (AC-3): the UI header shows each pool's probe windows as one line under the account row:
//   - pool name, most constraining window not yet reset (bar, percent, "resets in"), other windows as `window pct`;
//   - stale age when stale, "unknown" when unknown;
//   - red "limit reached until HH:MM" from blocked_until;
//   - the account row itself says "limit reached" only when every pool with windows is blocked, so an exhausted
//     agy gemini pool does not mark the whole account while 3p is still usable.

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

// AC-3: an agy account with two probe pools (gemini blocked at 100% with disabled 5h, 3p allowed at 17.3% with 5h at
// 0%) renders one line per pool under its account row and does not mark the account row limit reached; an account
// where every pool is blocked marks the account row limit reached; stale and unknown pools show their freshness.
func TestUIQuotaShowsProbePoolsWithPercentResetAndFreshness(t *testing.T) {
	readAt, gemReset, tpReset := plus(2*time.Hour), plus(5*24*time.Hour), plus(5*time.Hour)
	_, screen := uiProbeFixture(t, readAt, gemReset, tpReset)
	body := page(t, screen, "/ui/", http.StatusOK)
	rules := cssRules(get(t, screen, "/ui/static/faro.css", token).Body.String())
	all := tokens(body)

	// agy-varya: only gemini is blocked, so the account row itself does NOT say limit reached.
	hides(t, visible(uiAccountRow(t, body, "agy-varya")), "limit reached")

	gemLine, gemAt := uiPoolLine(t, body, "agy-varya", "gemini")
	tpLine, tpAt := uiPoolLine(t, body, "agy-varya", "3p")
	if gemAt == tpAt {
		t.Fatalf("gemini and 3p share one element instead of one line per pool:\n%s", gemLine)
	}
	gemText := visible(gemLine)
	shows(t, gemText, "gemini", "100%", "limit reached", instant(gemReset).Local().Format("15:04"))
	hides(t, gemText, "5h") // disabled 5h must not appear as a limiting or 0% window
	if slices.Contains(strings.Fields(gemText), "0%") {
		t.Errorf("disabled 5h rendered a 0%% token in gemini pool line: %q", gemText)
	}
	if pct, bar := barPercent(t, gemLine); !bar || pct != 100 {
		t.Errorf("gemini pool bar = (%v, %v), want (100, true): %s", pct, bar, gemLine)
	}
	if !hasRed(rules, all, body, gemLine, gemAt) {
		t.Errorf("blocked gemini pool line is not drawn in red (--bad): %s", gemLine)
	}

	tpText := visible(tpLine)
	shows(t, tpText, "3p", "17.3%", "resets", "5h", "0%")
	hides(t, tpText, "limit reached")
	if pct, bar := barPercent(t, tpLine); !bar || pct != 17.3 {
		t.Errorf("3p pool bar = (%v, %v), want (17.3, true): %s", pct, bar, tpLine)
	}
	if hasRed(rules, all, body, tpLine, tpAt) {
		t.Errorf("allowed 3p pool line is drawn in red: %s", tpLine)
	}

	// agy-dima: every pool is blocked -> account row says limit reached; pool line observed 2h ago shows stale age.
	shows(t, visible(uiAccountRow(t, body, "agy-dima")), "limit reached", instant(gemReset).Local().Format("15:04"))
	dimaGem, _ := uiPoolLine(t, body, "agy-dima", "gemini")
	shows(t, visible(dimaGem), "gemini", "2h ago")

	// agy-off: reset passed -> pool line shows unknown.
	offGem, _ := uiPoolLine(t, body, "agy-off", "gemini")
	shows(t, visible(offGem), "gemini", "unknown")
}
