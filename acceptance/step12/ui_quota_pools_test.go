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

// Task 58870, as task 77171 shapes it: a pool's sub-row sits under its account's row in the same columns, and the
// row is limited only when every pool with windows is blocked; ui_window_bars_test.go pins what each window shows.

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

// uiProbeFixture seeds three agy accounts via ProbeUsage: agy-varya fresh (beta blocked 100% + disabled 5h,
// alpha allowed 17.3% + 5h 0%), agy-dima stale (both pools blocked), and agy-off reset-passed (unknown).
func uiProbeFixture(t *testing.T, readAt, betaReset, alphaReset string) (*fixture, http.Handler) {
	t.Helper()
	f := usageProbeRouting(t, 60)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	post(t, w, "/v1/switches", switchBody("off-agy-off", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	beta, alpha := "beta", "alpha"
	rej, ok := contract.LimitWindowStatusRejected, contract.LimitWindowStatusAllowed
	pct100, pct40 := contract.Decimal("100"), contract.Decimal("40")
	gr, pr := contract.Timestamp(betaReset), contract.Timestamp(plus(30*time.Minute))

	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": twoPoolWindows(betaReset, alphaReset),
		"agy-dima": {
			{Pool: &beta, Window: "weekly", Status: &rej, UsedPct: &pct100, ResetsAt: &gr},
			{Pool: &alpha, Window: "weekly", Status: &rej, UsedPct: &pct100, ResetsAt: &gr},
		},
		"agy-off": {
			{Pool: &beta, Window: "weekly", Status: &ok, UsedPct: &pct40, ResetsAt: &pr},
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
