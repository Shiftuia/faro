package step12_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/internal/fakebin"
)

// Task 82953:
//   - AC-1: an agy account with known usage shows its groups' weekly and five-hour windows (% used, reset)
//     before any limit, using the facts the agy adapter reads; without fresh numbers it says when it last knew.
//   - AC-2: a bar at or near its limit, or limited, never renders in the calm colour; one colour rule for all CLIs,
//     with native meter appearance disabled so browsers cannot paint an exhausted bar green.
//   - AC-3: the subscription dollar figures (account row spend and counter strip) say they are API-price estimates.

// agyPreLimitJSON is a pre-limit `agy usage --json` reply matching the agy 1.5.31 wire shape (testdata/agy/usage-v1.5.31.json):
// Gemini weekly 77% remaining (23% used), 3p weekly 73% remaining (27% used) and 5h 47% remaining (53% used),
// all allowed with reset times. When gemini5hDisabled is false, Gemini 5h is 90% remaining (10% used).
func agyPreLimitJSON(gemWeekReset, gem5hReset, tpWeekReset, tp5hReset string, gemini5hDisabled bool) string {
	gem5h := `{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"` + gem5hReset + `"}`
	if gemini5hDisabled {
		gem5h = `{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","disabled":true,"remaining_fraction":1}`
	}
	return `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[` +
		`{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.77,"reset_time":"` + gemWeekReset + `"},` +
		gem5h + `]},` +
		`{"name":"Claude and GPT models","buckets":[` +
		`{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.73,"reset_time":"` + tpWeekReset + `"},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.47,"reset_time":"` + tp5hReset + `"}` +
		`]}]}}}` + "\n"
}

// writeFakeAgyUsage writes a fake agy binary that serves per-HOME JSON files from replyDir and exits 1 otherwise.
func writeFakeAgyUsage(t *testing.T, dir string, replies map[string]string) string {
	t.Helper()
	for home, body := range replies {
		must(t, os.MkdirAll(home, 0o700))
		must(t, os.WriteFile(filepath.Join(home, "usage.json"), []byte(body), 0o600))
	}
	bin := filepath.Join(dir, "fake-agy")
	script := "#!/bin/sh\nset -eu\nif [ \"${1-}\" = \"usage\" ] && [ \"${2-}\" = \"--json\" ] && [ -f \"$HOME/usage.json\" ]; then\n  cat \"$HOME/usage.json\"\n  exit 0\nfi\nexit 1\n"
	must(t, fakebin.Write(bin, []byte(script), 0o700))
	return bin
}

// agyPreLimitFixture configures four agy accounts (agy-varya with an earlier success and passed generic blocks,
// agy-clean never run, agy-stale probed 2h ago, agy-fallback whose probe fails after a success), probes them
// through the real agycli.UsageProbe against a fake agy binary, and returns the fixture and rendered /ui/ screen.
func agyPreLimitFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	const readOffset = 4 * time.Hour
	root := t.TempDir()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	names := []string{"agy-varya", "agy-clean", "agy-stale", "agy-fallback"}
	cfg.Routing.Accounts = nil
	homes := map[string]string{}
	for _, id := range names {
		home := filepath.Join(root, "homes", id)
		must(t, os.MkdirAll(home, 0o700))
		homes[id] = home
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, contract.Account{
			ID: contract.Key(id), CLI: contract.CLIAgy, Enabled: true, MaxConcurrent: 1,
			TokenFile: contract.AbsPath(home),
		})
	}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{{CLI: contract.CLIAgy, Model: "gemini-3.1-pro-high", Effort: contract.EffortHigh}},
	}}
	cfg.Quota.UsageProbeEveryMin = 60
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)

	// Seed an earlier succeeded turn 3h before read and old passed generic blocks on agy-varya and agy-fallback.
	lastOK := plus(readOffset - 3*time.Hour)
	for i, acc := range []string{"agy-varya", "agy-fallback"} {
		f.finished(t, 10+i, "execute", "succeeded", "", 5, lastOK)
		write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", acc, id((10+i)*10))
		for _, pool := range []string{"gemini", "3p"} {
			write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
 VALUES(?,?,'limit','rejected',NULL,?,?, 'turn', ?)`, acc, pool, plus(readOffset-3*time.Hour-time.Minute), plus(0), id((10+i)*10))
		}
	}

	gemWeek, gem5h := plus(readOffset+4*24*time.Hour), plus(readOffset+3*time.Hour)
	tpWeek, tp5h := plus(readOffset+4*24*time.Hour), plus(readOffset+2*time.Hour)
	bin := writeFakeAgyUsage(t, root, map[string]string{
		homes["agy-varya"]: agyPreLimitJSON(gemWeek, gem5h, tpWeek, tp5h, false),
		homes["agy-clean"]: agyPreLimitJSON(gemWeek, gem5h, tpWeek, tp5h, true),
		homes["agy-stale"]: agyPreLimitJSON(gemWeek, gem5h, tpWeek, tp5h, true),
	})

	// Probe agy-stale 2h before the read, then agy-varya and agy-clean 10m before the read.
	now := instant(plus(readOffset - 2*time.Hour))
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: agycli.NewUsageProbeAt(bin)})
	must(t, e.ProbeUsage(t.Context()))

	now = instant(plus(readOffset - 10*time.Minute))
	// Switch agy-stale off for the second tick so its windows stay 2h old, then switch it back on.
	w := f.writes(e)
	post(t, w, "/v1/switches", switchBody("off-stale", "account_off", 1, "agy-stale", "keep stale"), http.StatusOK)
	must(t, e.ProbeUsage(t.Context()))
	post(t, w, "/v1/switches", switchBody("on-stale", "account_off", 0, "agy-stale", "show stale"), http.StatusOK)

	return f, page(t, f.screen(at(plus(readOffset))), "/ui/", http.StatusOK)
}

// TestUIAgyAccountShowsGroupWindowsBeforeAnyLimit pins AC-1: an agy account with known usage from the agy usage
// adapter shows each model group's weekly and five-hour windows (% used, reset) as bars before any limit — even
// when it previously had passed generic blocks and a later successful turn — and without fresh numbers shows either
// the stale reading's age or "last ok <age>" as the other accounts do.
func TestUIAgyAccountShowsGroupWindowsBeforeAnyLimit(t *testing.T) {
	_, body := agyPreLimitFixture(t)

	varya := uiAccountRow(t, body, "agy-varya")
	want(t, rowState(t, varya), wordAvailable)
	if ws := windowsOf(t, varya); len(ws) != 0 {
		t.Errorf("agy-varya shows windows %q on its own row, want them on its pool sub-rows", labelsOf(ws))
	}
	tp, _ := uiPoolLine(t, body, "agy-varya", "3p")
	wantWindows(t, cliWindows{"agy-varya 3p", []string{"5h", "week"}, []float64{53, 27},
		[][]string{{"53%", "resets in 2h"}, {"27%", "resets in 4d"}}}, windowsOf(t, tp))
	hides(t, visible(tp), "last ok", "no data", "limited", "until")

	gem, _ := uiPoolLine(t, body, "agy-varya", "gemini")
	wantWindows(t, cliWindows{"agy-varya gemini", []string{"5h", "week"}, []float64{10, 23},
		[][]string{{"10%", "resets in 3h"}, {"23%", "resets in 4d"}}}, windowsOf(t, gem))
	hides(t, visible(gem), "last ok", "no data", "limited", "until")

	clean := uiAccountRow(t, body, "agy-clean")
	want(t, rowState(t, clean), wordAvailable)
	cleanTP, _ := uiPoolLine(t, body, "agy-clean", "3p")
	wantWindows(t, cliWindows{"agy-clean 3p", []string{"5h", "week"}, []float64{53, 27},
		[][]string{{"53%", "resets in 2h"}, {"27%", "resets in 4d"}}}, windowsOf(t, cleanTP))
	cleanGem, _ := uiPoolLine(t, body, "agy-clean", "gemini")
	wantWindows(t, cliWindows{"agy-clean gemini", []string{"week"}, []float64{23},
		[][]string{{"23%", "resets in 4d"}}}, windowsOf(t, cleanGem))
	hides(t, visible(cleanGem), "5h", "0%", "last ok", "no data")

	staleTP, _ := uiPoolLine(t, body, "agy-stale", "3p")
	wantWindows(t, cliWindows{"agy-stale 3p", []string{"5h", "week"}, []float64{53, 27},
		[][]string{{"53%", "resets in 2h", "2h ago"}, {"27%", "resets in 4d", "2h ago"}}}, windowsOf(t, staleTP))
	staleGem, _ := uiPoolLine(t, body, "agy-stale", "gemini")
	wantWindows(t, cliWindows{"agy-stale gemini", []string{"week"}, []float64{23},
		[][]string{{"23%", "resets in 4d", "2h ago"}}}, windowsOf(t, staleGem))

	fb := uiAccountRow(t, body, "agy-fallback")
	want(t, rowState(t, fb), wordAvailable)
	for _, pool := range []string{"3p", "gemini"} {
		line, _ := uiPoolLine(t, body, "agy-fallback", pool)
		if ws := windowsOf(t, line); len(ws) != 0 {
			t.Errorf("agy-fallback %s without usage numbers shows windows %q", pool, labelsOf(ws))
		}
		shows(t, visible(line), "last ok 3h ago")
		hides(t, visible(line), "%")
	}
}

// barColourFixture configures subscription, codex and agy accounts covering calm, warning, high/near-limit,
// rejected, generic-block and reset windows, so AC-2 can verify one colour rule across every CLI.
func barColourFixture(t *testing.T) (*fixture, string, string) {
	t.Helper()
	const readAt = 30 * time.Minute
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	accounts := []struct {
		id  string
		cli contract.CLI
	}{
		{"sub-levels", contract.CLISubscription},
		{"sub-high", contract.CLISubscription},
		{"sub-limit", contract.CLISubscription},
		{"codex-levels", contract.CLICodex},
		{"codex-high", contract.CLICodex},
		{"codex-limit", contract.CLICodex},
		{"agy-levels", contract.CLIAgy},
		{"agy-dima", contract.CLIAgy},
		{"agy-reset", contract.CLIAgy},
	}
	cfg.Routing.Accounts = nil
	for _, a := range accounts {
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, contract.Account{
			ID: contract.Key(a.id), CLI: a.cli, Enabled: true, MaxConcurrent: 1,
			TokenFile: contract.AbsPath("/home/fixture/.config/faro/" + a.id),
		})
	}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{{CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: contract.EffortHigh}},
	}}
	cfg.Quota.UsageProbeEveryMin = 60
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)

	e := f.brokerEngine(at(epoch), brokertest.NewFake("held"))
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: &fakeUsageProber{
		errs: map[contract.Key]error{"agy-levels": errors.New("seeded directly")},
	}})
	rows := []struct {
		account, pool, window, status string
		pct                           any
		resets                        time.Duration
	}{
		{"sub-levels", "default", "five_hour", "allowed", 23, 2 * time.Hour},
		{"sub-levels", "default", "seven_day", "allowed", 80, 4 * 24 * time.Hour},
		{"sub-high", "default", "seven_day", "allowed_warning", 92, 4 * 24 * time.Hour},
		{"sub-limit", "default", "five_hour", "rejected", 100, time.Hour},
		{"codex-levels", "default", "five_hour", "allowed", 23, 2 * time.Hour},
		{"codex-levels", "default", "seven_day", "allowed", 80, 4 * 24 * time.Hour},
		{"codex-high", "default", "seven_day", "allowed", 92, 4 * 24 * time.Hour},
		{"codex-limit", "default", "limit", "rejected", nil, time.Hour},
		{"agy-levels", "3p", "5h", "allowed", 23, 2 * time.Hour},
		{"agy-levels", "3p", "weekly", "allowed", 80, 4 * 24 * time.Hour},
		{"agy-levels", "gemini", "weekly", "allowed", 92, 4 * 24 * time.Hour},
		// agy-dima: both groups limited (one rejected weekly 100%, one generic limit block).
		{"agy-dima", "3p", "weekly", "rejected", 100, 4 * 24 * time.Hour},
		{"agy-dima", "gemini", "limit", "rejected", nil, 6 * 24 * time.Hour},
		// agy-reset: a previously rejected window whose reset has passed -> 0% calm.
		{"agy-reset", "3p", "weekly", "rejected", 100, -5 * time.Minute},
		{"agy-reset", "gemini", "weekly", "allowed", 23, 4 * 24 * time.Hour},
	}
	for _, r := range rows {
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source)
 VALUES(?,?,?,?,?,?,?,'probe')`, r.account, r.pool, r.window, r.status, r.pct, plus(readAt+r.resets), plus(0))
	}
	h := f.screen(at(plus(readAt)))
	body := page(t, h, "/ui/", http.StatusOK)
	css := get(t, h, "/ui/static/faro.css", token).Body.String()
	return f, body, css
}

// barFillSpec is what the stylesheet gives one bar element: its resolved fill colours and whether native OS
// meter/progress chrome is disabled so WebKit/Safari cannot override the fill with a green native widget.
type barFillSpec struct {
	colours          []string
	nativeDisabled   bool
	customAppearance string
}

// inspectBar reads the CSS fill colours and native-appearance override of the bar inside window markup w.
func inspectBar(t *testing.T, rules []cssRule, all []htmlTag, body string, w shownWindow) barFillSpec {
	t.Helper()
	bars := append(named(w.markup, "meter"), named(w.markup, "progress")...)
	if len(bars) != 1 {
		t.Fatalf("window %q holds %d bars, want 1", w.text, len(bars))
	}
	at := strings.Index(body, w.markup) + strings.Index(w.markup, bars[0])
	var self htmlTag
	var around []htmlTag
	for _, k := range all {
		switch {
		case k.closing || k.start > at:
		case k.start == at:
			self = k
		case at < k.start+len(outer(body, all, k)):
			around = append(around, k)
		}
	}
	activeMeterPseudo := activeWebkitMeterPseudo(self)
	// Track the last matching declaration per fill target so later overrides replace base rules, as CSS cascades.
	fillByTarget := map[string]string{}
	var app, webkitApp, bg string
	for _, r := range rules {
		for _, sel := range r.selectors {
			base, pseudo, isPseudo := strings.Cut(sel, "::")
			if isPseudo {
				if len(r.selectors) != 1 || !isFillPseudo(pseudo, activeMeterPseudo) || !selects(base, self, around) {
					continue
				}
				if v, ok := r.decls["background"]; ok {
					fillByTarget[pseudo] = v
				} else if v, ok := r.decls["background-color"]; ok {
					fillByTarget[pseudo] = v
				}
				continue
			}
			if !selects(base, self, around) {
				continue
			}
			if v, ok := r.decls["appearance"]; ok {
				app = v
			}
			if v, ok := r.decls["-webkit-appearance"]; ok {
				webkitApp = v
			}
			if v, ok := r.decls["background"]; ok {
				bg = v
			} else if v, ok := r.decls["background-color"]; ok {
				bg = v
			}
			if v, ok := r.decls["accent-color"]; ok {
				fillByTarget["accent-color"] = v
			}
		}
	}
	resolved := make([]string, 0, len(fillByTarget))
	for _, v := range fillByTarget {
		resolved = append(resolved, resolveElementVar(rules, self, around, v))
	}
	slices.Sort(resolved)
	resolved = slices.Compact(resolved)
	return barFillSpec{
		colours:          resolved,
		nativeDisabled:   app == "none" || webkitApp == "none" || bg != "",
		customAppearance: app + "/" + webkitApp + "/" + bg,
	}
}

// activeWebkitMeterPseudo picks which ::-webkit-meter-*-value pseudo-element WebKit applies to a <meter> tag.
func activeWebkitMeterPseudo(tag htmlTag) string {
	if tag.name != "meter" {
		return ""
	}
	low, hasLow := parseAttrFloat(tag.attrs, "low")
	high, hasHigh := parseAttrFloat(tag.attrs, "high")
	opt, hasOpt := parseAttrFloat(tag.attrs, "optimum")
	val, hasVal := parseAttrFloat(tag.attrs, "value")
	if !hasVal || (!hasLow && !hasHigh) {
		return "-webkit-meter-optimum-value"
	}
	if !hasOpt {
		opt = 50
	}
	// When optimum is in the low region (lower % used is better): <low is optimum, low..high suboptimum, >=high even-less-good.
	if hasLow && hasHigh && opt <= low {
		switch {
		case val < low:
			return "-webkit-meter-optimum-value"
		case val < high:
			return "-webkit-meter-suboptimum-value"
		default:
			return "-webkit-meter-even-less-good-value"
		}
	}
	return "-webkit-meter-optimum-value"
}

func parseAttrFloat(attrs map[string]string, key string) (float64, bool) {
	s, ok := attrs[key]
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func isFillPseudo(pseudo, activeMeter string) bool {
	return pseudo == activeMeter || pseudo == "-moz-meter-bar" ||
		pseudo == "-webkit-progress-value" || pseudo == "-moz-progress-bar"
}

// resolveElementVar replaces a var(--custom) declared on self or an ancestor with its value, keeping :root tokens.
func resolveElementVar(rules []cssRule, self htmlTag, around []htmlTag, value string) string {
	name, ok := strings.CutPrefix(value, "var(")
	if !ok {
		return value
	}
	name, _, _ = strings.Cut(name, ")")
	name, _, _ = strings.Cut(name, ",")
	name = strings.TrimSpace(name)
	found := ""
	for _, r := range rules {
		v, ok := r.decls[name]
		if !ok {
			continue
		}
		if slices.ContainsFunc(r.selectors, func(sel string) bool {
			if strings.Contains(sel, ":root") || strings.Contains(sel, "::") {
				return false
			}
			if selects(sel, self, around) {
				return true
			}
			for i, anc := range around {
				if selects(sel, anc, around[:i]) {
					return true
				}
			}
			return false
		}) {
			found = v
		}
	}
	if found != "" {
		return found
	}
	return value
}

func hasToken(colours []string, substr string) bool {
	return slices.ContainsFunc(colours, func(c string) bool { return strings.Contains(c, substr) })
}

func windowByLabel(t *testing.T, row, label string) shownWindow {
	t.Helper()
	ws := windowsOf(t, row)
	for _, w := range ws {
		if w.label == label {
			return w
		}
	}
	t.Fatalf("no window labelled %q in %q (got %q)", label, visible(row), labelsOf(ws))
	return shownWindow{}
}

// TestUILimitBarColourFollowsUsedShareAndLimitStateAcrossCLIs pins AC-2: bars colour by % used and limited state
// under one rule for every CLI (subscription, codex, agy). A bar at or near its limit (80%, 92%) or limited
// (rejected 100%, generic limit block as on agy-dima) never renders in the calm colour, disables native meter
// appearance so Safari/WebKit cannot fall back to native green, and matches across all CLIs; a reset window (0%)
// returns to the calm colour.
func TestUILimitBarColourFollowsUsedShareAndLimitStateAcrossCLIs(t *testing.T) {
	_, body, css := barColourFixture(t)
	all := tokens(body)
	for _, width := range []float64{1280, phonePx} {
		checkBarColoursAtWidth(t, rulesAt(css, width), all, body, width)
	}
}

func checkBarColoursAtWidth(t *testing.T, rules []cssRule, all []htmlTag, body string, width float64) {
	t.Helper()
	check := func(w shownWindow) barFillSpec { return inspectBar(t, rules, all, body, w) }
	subRow := uiAccountRow(t, body, "sub-levels")
	codexRow := uiAccountRow(t, body, "codex-levels")
	agyTP, _ := uiPoolLine(t, body, "agy-levels", "3p")
	agyGem, _ := uiPoolLine(t, body, "agy-levels", "gemini")

	calmSub := check(windowByLabel(t, subRow, "5h"))
	assertUniformBand(t, width, "calm 23%", calmSub, map[string]barFillSpec{
		"sub 23%": calmSub, "codex 23%": check(windowByLabel(t, codexRow, "5h")), "agy 23%": check(windowByLabel(t, agyTP, "5h")),
	}, func(name string, spec barFillSpec) {
		if hasToken(spec.colours, "--warn") || hasToken(spec.colours, "--bad") {
			t.Errorf("at %.0f px %s renders warning/alarm (%q), want calm", width, name, spec.colours)
		}
	})

	assertNonCalmBand(t, width, calmSub.colours, false, map[string]barFillSpec{
		"sub 80%": check(windowByLabel(t, subRow, "week")), "codex 80%": check(windowByLabel(t, codexRow, "week")),
		"agy 80%": check(windowByLabel(t, agyTP, "week")),
	})
	assertNonCalmBand(t, width, calmSub.colours, false, map[string]barFillSpec{
		"sub 92%": check(windowByLabel(t, uiAccountRow(t, body, "sub-high"), "week")),
		"codex 92%": check(windowByLabel(t, uiAccountRow(t, body, "codex-high"), "week")),
		"agy 92%": check(windowByLabel(t, agyGem, "week")),
	})

	dimaTP, _ := uiPoolLine(t, body, "agy-dima", "3p")
	dimaGem, _ := uiPoolLine(t, body, "agy-dima", "gemini")
	assertNonCalmBand(t, width, calmSub.colours, true, map[string]barFillSpec{
		"sub limit":             check(windowsOf(t, uiAccountRow(t, body, "sub-limit"))[0]),
		"codex limit":           check(windowsOf(t, uiAccountRow(t, body, "codex-limit"))[0]),
		"agy-dima 3p limit":     check(windowsOf(t, dimaTP)[0]),
		"agy-dima gemini limit": check(windowsOf(t, dimaGem)[0]),
	})

	resetTP, _ := uiPoolLine(t, body, "agy-reset", "3p")
	if spec := check(windowByLabel(t, resetTP, "week")); hasToken(spec.colours, "--bad") || hasToken(spec.colours, "--warn") {
		t.Errorf("at %.0f px reset 0%% bar renders warning/alarm (%q), want calm", width, spec.colours)
	}
}

func assertUniformBand(t *testing.T, width float64, band string, ref barFillSpec, group map[string]barFillSpec, each func(string, barFillSpec)) {
	t.Helper()
	for name, spec := range group {
		each(name, spec)
		if !slices.Equal(spec.colours, ref.colours) {
			t.Errorf("at %.0f px %s (%s) colours %q differ from %q; want one rule for all CLIs", width, name, band, spec.colours, ref.colours)
		}
	}
}

func assertNonCalmBand(t *testing.T, width float64, calm []string, requireAlarm bool, group map[string]barFillSpec) {
	t.Helper()
	var ref barFillSpec
	first := true
	for name, spec := range group {
		if first {
			ref, first = spec, false
		}
		if len(spec.colours) == 0 || slices.Equal(spec.colours, calm) {
			t.Errorf("at %.0f px %s renders in calm/unstyled colour %q (calm is %q)", width, name, spec.colours, calm)
		}
		if requireAlarm && !hasToken(spec.colours, "--bad") {
			t.Errorf("at %.0f px exhausted bar %s colours %q, want alarm (--bad)", width, name, spec.colours)
		} else if !requireAlarm && !hasToken(spec.colours, "--warn") && !hasToken(spec.colours, "--bad") {
			t.Errorf("at %.0f px near-limit bar %s colours %q lack --warn or --bad", width, name, spec.colours)
		}
		if !spec.nativeDisabled {
			t.Errorf("at %.0f px %s leaves native meter appearance enabled (%q), so WebKit/Safari draws green", width, name, spec.customAppearance)
		}
		if !slices.Equal(spec.colours, ref.colours) {
			t.Errorf("at %.0f px %s colours %q differ from %q; want one rule for all CLIs", width, name, spec.colours, ref.colours)
		}
	}
}

// saysAPIPriceEstimate reports whether the element's visible text or title attribute labels the dollar figure as an
// API-price estimate (both "api" and "est", case-insensitive).
func saysAPIPriceEstimate(t *testing.T, el string) bool {
	t.Helper()
	combined := strings.ToLower(visible(el) + " " + startOf(t, el).attrs["title"])
	return strings.Contains(combined, "api") && strings.Contains(combined, "est")
}

// TestUISubscriptionDollarFiguresSayAPIPriceEstimate pins AC-3: the subscription account's dollar figure and the
// 24h counter strip figure both state (in short wording and/or tooltip) that they are API-price estimates rather than
// money paid, on both /ui/ and /ui/live, while preserving the formatted dollar amounts and the accounts header rule.
func TestUISubscriptionDollarFiguresSayAPIPriceEstimate(t *testing.T) {
	f := setup(t)
	base := f.cfg.Routing.Accounts[0]
	base.CLI = contract.CLISubscription
	sub2 := base
	sub2.ID = "claude-exact"
	codex := base
	codex.ID, codex.CLI = "codex-a", contract.CLICodex
	f.cfg.Routing.Accounts = []contract.Account{base, sub2, codex}

	// primary-account: partial 24h ($50.55) plus an older run in the 7d window ($70.00 -> 7d ~$120.55).
	f.finished(t, 10, "execute", "succeeded", "", 5, plus(48*time.Hour), invSeed{cost: "50.55", partial: true})
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(48*time.Hour), id(100))
	f.finished(t, 11, "execute", "succeeded", "", 5, plus(12*time.Hour), invSeed{cost: "70"})
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(12*time.Hour), id(110))
	// claude-exact: 24h $12.34, no partial flag.
	f.finished(t, 12, "execute", "succeeded", "", 5, plus(48*time.Hour), invSeed{cost: "12.34"})
	write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", "claude-exact", id(120))
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(48*time.Hour), id(120))
	// codex-a: unreported cost (null) so the 24h total is partial (~$62.89).
	f.finished(t, 13, "execute", "succeeded", "", 5, plus(48*time.Hour), invSeed{cost: nil})
	write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", "codex-a", id(130))
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(48*time.Hour), id(130))

	h := f.screen(at(plus(49 * time.Hour)))
	for _, path := range []string{"/ui/", "/ui/live"} {
		body := page(t, h, path, http.StatusOK)

		for acc, wantAmt := range map[string]string{"primary-account": "~$50.55", "claude-exact": "$12.34"} {
			row := uiAccountRow(t, body, acc)
			spends := withClass(row, "acc-spend")
			if len(spends) != 1 {
				t.Fatalf("%s %s: %d .acc-spend elements, want 1", path, acc, len(spends))
			}
			shows(t, visible(spends[0]), wantAmt)
			if !saysAPIPriceEstimate(t, spends[0]) {
				t.Errorf("%s %s .acc-spend (%q, title %q) does not say it is an API-price estimate",
					path, acc, visible(spends[0]), startOf(t, spends[0]).attrs["title"])
			}
		}

		countSpend := byID(t, body, "count-spend")
		if !slices.Contains(strings.Fields(visible(countSpend)), "~$62.89") {
			t.Errorf("%s #count-spend reads %q, want ~$62.89 as a token", path, visible(countSpend))
		}
		if !saysAPIPriceEstimate(t, countSpend) {
			t.Errorf("%s #count-spend (%q, title %q) does not say it is an API-price estimate",
				path, visible(countSpend), startOf(t, countSpend).attrs["title"])
		}

		// Preserve the accounts block invariant: "used" appears only once (in the limits header).
		if n := strings.Count(visible(byID(t, body, "accounts")), "used"); n != 1 {
			t.Errorf("%s #accounts says \"used\" %d times, want 1", path, n)
		}
	}
}
