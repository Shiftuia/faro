package step12_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 1536: the header's account chips come from /v1/quota: one chip per pool and window, naming the account, the
// pool unless it is `default`, and the window, its status (unknown when null) as the chip's class and "resets in"
// when the window reports a reset; a signed-out account also carries one `chip-signed-out` chip reading "signed
// out"; an account never observed reads "not reported yet".
func TestUIQuotaChipsByPoolAndSignedOut(t *testing.T) {
	f := setup(t)
	base := f.cfg.Routing.Accounts[0]
	f.cfg.Routing.Accounts = nil
	for _, name := range []string{"acct-pools", "acct-out", "acct-none"} {
		a := base
		a.ID = contract.Key(name)
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, a)
	}
	f.finished(t, 10, "execute", "succeeded", "", 5, epoch)
	f.finished(t, 11, "execute", "failed", "auth", 5, epoch)
	pools := []object{
		{"window": "five_hour", "status": "rejected", "resets_at": gateTime},
		{"window": "seven_day", "status": "allowed", "resets_at": nil, "used_pct": 12.5},
		{"pool": "spark", "window": "five_hour", "status": nil, "resets_at": gateTime},
	}
	seedQuota(t, f, "acct-pools", 100, pools)
	seedQuota(t, f, "acct-out", 110, []object{{"window": "five_hour", "status": "allowed", "resets_at": gateTime}})
	must(t, f.engine(at(epoch)).RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "acct-out"))

	header := byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "health")
	signedOut := func(chips []string) int {
		n := 0
		for _, c := range chips {
			words := strings.FieldsFunc(visible(c), notKeyRune)
			if startOf(t, c).hasClass("chip-signed-out") && slices.Contains(words, "signed") && slices.Contains(words, "out") {
				n++
			}
		}
		return n
	}

	chips := accountChips(header, "acct-pools")
	want(t, len(chips), len(pools))
	want(t, signedOut(chips), 0)
	for i, w := range pools {
		status, pool := "unknown", ""
		if w["status"] != nil {
			status = w["status"].(string)
		}
		if p, ok := w["pool"]; ok {
			pool = p.(string)
		}
		words := strings.FieldsFunc(visible(chips[i]), notKeyRune)
		if !startOf(t, chips[i]).hasClass("chip-"+status) || !slices.Contains(words, w["window"].(string)) {
			t.Errorf("chip %d is %q (classes %q), want window %s with chip-%s", i, visible(chips[i]), startOf(t, chips[i]).classes(), w["window"], status)
		}
		if slices.Contains(words, "spark") != (pool == "spark") || slices.Contains(words, "default") {
			t.Errorf("chip %d is %q, want the pool named only when it is not default (%q)", i, visible(chips[i]), pool)
		}
		if resets := strings.Contains(visible(chips[i]), resetsIn); resets != (w["resets_at"] != nil) {
			t.Errorf("chip %d is %q: %q shown %v, want it only when the window reports a reset", i, visible(chips[i]), resetsIn, resets)
		}
	}

	out := accountChips(header, "acct-out")
	want(t, len(out), 2)
	want(t, signedOut(out), 1)
	if !slices.ContainsFunc(out, func(c string) bool { return startOf(t, c).hasClass("chip-allowed") }) {
		t.Errorf("a signed-out account's windows are still shown: %q", out)
	}

	none := accountChips(header, "acct-none")
	if len(none) != 1 || !strings.Contains(visible(none[0]), "not reported yet") || signedOut(none) != 0 {
		t.Errorf("an account never observed shows %q, want one chip reading not reported yet", none)
	}
}
