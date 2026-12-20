package step12_test

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
)

// Task 77171: every limit window an account has is its own small bar with its label (the window's own name in
// words), its percent used and when it resets. A blocked window is a full bar in the limit colour "until" its end; a
// window whose reset passed reads reset at 0 % and stays; a window with no share (agy's disabled five-hour limit) is
// not shown, never a fake 0 %. An account with one pool shows its windows on its own row; one with more shows one
// sub-row per pool in the same columns. Each CLI's window set is the one its usage adapter reads from its recorded
// capture.

// windowsRead is when the windows fixture's screen is read, after epoch.
const windowsRead = 10 * time.Minute

// windowsAccounts are the windows fixture's accounts in config order.
var windowsAccounts = []struct {
	id  string
	cli contract.CLI
}{
	{"claude-sub", contract.CLISubscription},
	{"claude-limit", contract.CLISubscription},
	{"codex-a", contract.CLICodex},
	{"codex-hit", contract.CLICodex},
	{"agy-varya", contract.CLIAgy},
	{"opencode-a", contract.CLIOpencode},
	{"reset-a", contract.CLICodex},
	{"labels-a", contract.CLISubscription},
	{"labels-b", contract.CLICodex},
	{"codex-live", contract.CLICodex},
	{"codex-passed", contract.CLICodex},
	{"codex-gone", contract.CLICodex},
	{"agy-hit", contract.CLIAgy},
}

// windowRow is one quota window the windows fixture stores in an account's default pool.
type windowRow struct {
	account, window string
	status, pct     any
	// resets and observed are offsets from the read; observed zero is epoch.
	resets   *time.Duration
	observed time.Duration
}

// after is a pointer to d, a window's reset as an offset from the read.
func after(d time.Duration) *time.Duration { return &d }

// windowRows are the stored windows, transcribed from each CLI's recorded capture as its adapter reads it:
// claude-sub from testdata/claude/v1-seven-day-warning-ok.stdout.jsonl (five_hour 11 %, seven_day 83 % with a
// warning), claude-limit from v1-five-hour-429.stdout.jsonl (five_hour rejected, seven_day 80 %), codex-a from
// testdata/codex/rate-limits.rollout.jsonl's last event (primary as five_hour 12.5 %, secondary as seven_day 41 %),
// codex-hit a limit failure's `limit` window with no share. reset-a holds windows whose reset passed, labels-a and
// labels-b one distinct share per window name. Task 78203's generic blocks (a `limit` rejection, no window name, no
// share): codex-live holds one still ahead beside its two windows, codex-passed one already passed beside its two
// windows (codex-vpbobrova's third row), codex-gone only a passed one.
func windowRows() []windowRow {
	stale := windowsRead - 6*time.Hour
	return []windowRow{
		{"claude-sub", "five_hour", "allowed", 11, after(4 * time.Hour), 0},
		{"claude-sub", "seven_day", "allowed_warning", 83, after(2 * 24 * time.Hour), 0},
		{"claude-limit", "five_hour", "rejected", 100, after(90 * time.Minute), 0},
		{"claude-limit", "seven_day", "allowed", 80, after(3 * 24 * time.Hour), 0},
		{"codex-a", "five_hour", "allowed", 12.5, after(2 * time.Hour), 0},
		{"codex-a", "seven_day", "allowed", 41, after(4 * 24 * time.Hour), 0},
		{"codex-hit", "limit", "rejected", nil, after(time.Hour), 0},
		{"reset-a", "five_hour", "rejected", 100, after(-time.Hour), stale},
		{"reset-a", "seven_day_opus", "allowed", 70, after(-30 * time.Minute), stale},
		{"reset-a", "seven_day", "allowed", 20, after(3 * 24 * time.Hour), stale},
		{"labels-a", "seven_day", "allowed", 20, after(5 * 24 * time.Hour), 0},
		{"labels-a", "five_hour", "allowed", 10, after(3 * time.Hour), 0},
		{"labels-a", "seven_day_opus", "allowed", 30, after(5 * 24 * time.Hour), 0},
		{"labels-b", "weekly", "allowed", 50, after(5 * 24 * time.Hour), 0},
		{"labels-b", "5h", "allowed", 40, after(3 * time.Hour), 0},
		{"labels-b", "monthly_requests", "allowed", 60, after(20 * 24 * time.Hour), 0},
		{"codex-live", "five_hour", "allowed", 35, after(3 * time.Hour), 0},
		{"codex-live", "seven_day", "allowed", 60, after(4 * 24 * time.Hour), 0},
		{"codex-live", "limit", "rejected", nil, after(50 * time.Minute), 0},
		{"codex-passed", "five_hour", "allowed", 30, after(2 * time.Hour), 0},
		{"codex-passed", "seven_day", "allowed", 50, after(5 * 24 * time.Hour), 0},
		{"codex-passed", "limit", "rejected", nil, after(-5 * time.Minute), 0},
		{"codex-gone", "limit", "rejected", nil, after(-time.Minute), 0},
	}
}

// agyHitPools are agy-hit's stored windows by pool: a generic block still ahead on its gemini pool, two windows in
// use on its 3p pool. Offsets are from the read, observed at epoch.
var agyHitPools = []struct {
	pool, window string
	status, pct  any
	resets       time.Duration
}{
	{"gemini", "limit", "rejected", nil, 2 * time.Hour},
	{"3p", "5h", "allowed", 10, 3 * time.Hour},
	{"3p", "weekly", "allowed", 20, 5 * 24 * time.Hour},
}

// agyGeminiReset and agyThirdPartyReset are when agy-varya's probed weekly windows reset.
var agyGeminiReset, agyThirdPartyReset = plus(5 * 24 * time.Hour), plus(5 * time.Hour)

// windowsFixture configures windowsAccounts, probes agy-varya's usage through the prober fake replaying
// testdata/agy/usage-v1.5.31.json (agyProbeWindows: gemini weekly blocked at 100 % with its five-hour limit
// disabled, 3p weekly 17.3 % and five-hour 0 %), stores windowRows and agyHitPools and renders the screen at the read.
func windowsFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	cfg.Routing.Accounts = nil
	for _, a := range windowsAccounts {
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
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": agyProbeWindows(agyGeminiReset, agyThirdPartyReset),
	}, errs: map[contract.Key]error{"agy-hit": errors.New("fixture: agy-hit's windows are stored, not probed")}}})
	must(t, e.ProbeUsage(t.Context()))
	for _, w := range windowRows() {
		var resets any
		if w.resets != nil {
			resets = plus(windowsRead + *w.resets)
		}
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source)
 VALUES(?,'default',?,?,?,?,?,'probe')`, w.account, w.window, w.status, w.pct, resets, plus(w.observed))
	}
	for _, w := range agyHitPools {
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source)
 VALUES('agy-hit',?,?,?,?,?,?,'probe')`, w.pool, w.window, w.status, w.pct, plus(windowsRead+w.resets), plus(0))
	}
	return f, page(t, f.screen(at(plus(windowsRead))), "/ui/", http.StatusOK)
}

// cliWindows is what one account's row of the windows fixture shows: its windows' labels and shares in order, and
// text each window shows.
type cliWindows struct {
	account string
	labels  []string
	shares  []float64
	texts   [][]string
}

// TestUIEveryCLIShowsEachOfItsWindows pins AC-2 per CLI: a Claude subscription and a Codex account each show their
// five-hour and weekly windows as two bars on their row, five-hour first, with percent used and reset; an agy
// account with two pools shows no window on its own row and one sub-row per pool in the same columns (the 3p pool's
// 5h at 0 % and week at 17.3 %; the gemini pool's week as a full bar until its end, no 5h and no 0 %); an OpenCode
// account, which has no usage command, shows no bar and no percent, only its note. A one-pool account never names
// its pool.
func TestUIEveryCLIShowsEachOfItsWindows(t *testing.T) {
	_, body := windowsFixture(t)
	for _, c := range []cliWindows{
		{"claude-sub", []string{"5h", "week"}, []float64{11, 83}, [][]string{{"11%", "resets in 4h"}, {"83%", "resets in 2d"}}},
		{"codex-a", []string{"5h", "week"}, []float64{12.5, 41}, [][]string{{"12.5%", "resets in 2h"}, {"41%", "resets in 4d"}}},
	} {
		row := uiAccountRow(t, body, c.account)
		want(t, rowState(t, row), wordAvailable)
		wantWindows(t, c, windowsOf(t, row))
		hides(t, visible(row), "default", "_")
		if lines := poolLines(t, body, c.account); len(lines) != 0 {
			t.Errorf("one-pool account %s shows %d pool sub-rows: %q", c.account, len(lines), lines)
		}
	}

	varya := uiAccountRow(t, body, "agy-varya")
	want(t, rowState(t, varya), wordAvailable)
	if ws := windowsOf(t, varya); len(ws) != 0 {
		t.Errorf("agy-varya, with two pools, shows windows %q on its own row, want them on its pool sub-rows", labelsOf(ws))
	}
	if lines := poolLines(t, body, "agy-varya"); len(lines) != 2 {
		t.Errorf("agy-varya shows %d pool sub-rows, want one per pool (2): %q", len(lines), lines)
	}
	thirdParty, _ := uiPoolLine(t, body, "agy-varya", "3p")
	wantWindows(t, cliWindows{"3p", []string{"5h", "week"}, []float64{0, 17.3}, [][]string{{"0%"}, {"17.3%", "resets in"}}},
		windowsOf(t, thirdParty))
	hides(t, visible(thirdParty), "limit", "until")
	gemini, _ := uiPoolLine(t, body, "agy-varya", "gemini")
	ws := windowsOf(t, gemini)
	wantWindows(t, cliWindows{"gemini", []string{"week"}, []float64{100}, [][]string{{"100%", "until"}}}, ws)
	shows(t, visible(gemini), "limited until")
	hides(t, visible(gemini), "5h")
	if slices.Contains(strings.Fields(visible(gemini)), "0%") {
		t.Errorf("the disabled five-hour window shows as 0%% on the gemini sub-row: %q", visible(gemini))
	}
	if len(ws) == 1 {
		localTime(t, ws[0].markup, agyGeminiReset)
	}

	opencode := uiAccountRow(t, body, "opencode-a")
	want(t, rowState(t, opencode), wordAvailable)
	if ws := windowsOf(t, opencode); len(ws) != 0 {
		t.Errorf("OpenCode, with no usage command, shows windows %q", labelsOf(ws))
	}
	shows(t, visible(opencode), "no data")
	hides(t, visible(opencode), "%")
}

// wantWindows checks shown against c's labels, shares and texts.
func wantWindows(t *testing.T, c cliWindows, shown []shownWindow) {
	t.Helper()
	if got := labelsOf(shown); !slices.Equal(got, c.labels) {
		t.Errorf("%s shows the windows %q, want %q", c.account, got, c.labels)
		return
	}
	if got := sharesOf(shown); !slices.Equal(got, c.shares) {
		t.Errorf("%s's bars show %v%%, want %v%%", c.account, got, c.shares)
	}
	for i, w := range shown {
		shows(t, w.text, c.texts[i]...)
	}
}

// TestUIABlockedWindowIsAFullLimitBarUntilItsEnd pins AC-2's blocked window: a rejected window whose reset is ahead
// is a full bar drawn in the limit colour (var(--bad)) with its percent when reported and "until" its end's local
// time, while the account's other window keeps its own share, not red; a generic block that holds (task 78203) is
// one full bar with no percent, red like a blocked window; a window that is not blocked, and a generic block that
// passed, is never drawn in the limit colour.
func TestUIABlockedWindowIsAFullLimitBarUntilItsEnd(t *testing.T) {
	f, body := windowsFixture(t)
	rules := rulesAt(get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String(), 1280)
	all := tokens(body)

	limited := uiAccountRow(t, body, "claude-limit")
	if state := rowState(t, limited); !strings.HasPrefix(state, wordLimited+" ") {
		t.Errorf("claude-limit, its only pool blocked, reads %q, want %q and its time", state, wordLimited)
	}
	ws := windowsOf(t, limited)
	wantWindows(t, cliWindows{"claude-limit", []string{"5h", "week"}, []float64{100, 80},
		[][]string{{"100%", "until"}, {"80%", "resets in 3d"}}}, ws)
	if len(ws) == 2 {
		localTime(t, ws[0].markup, plus(windowsRead+90*time.Minute))
		hides(t, ws[1].text, "until")
	}

	hit := uiAccountRow(t, body, "codex-hit")
	ws = append(ws, windowsOf(t, hit)...)
	hides(t, visible(hit), "%")
	live := uiAccountRow(t, body, "codex-live")
	ws = append(ws, windowsOf(t, live)...)
	agyGemini, _ := uiPoolLine(t, body, "agy-hit", "gemini")
	agyThirdParty, _ := uiPoolLine(t, body, "agy-hit", "3p")
	ws = append(append(ws, windowsOf(t, agyGemini)...), windowsOf(t, agyThirdParty)...)
	ws = append(ws, windowsOf(t, uiAccountRow(t, body, "codex-passed"))...)

	gemini, _ := uiPoolLine(t, body, "agy-varya", "gemini")
	thirdParty, _ := uiPoolLine(t, body, "agy-varya", "3p")
	ws = append(append(ws, windowsOf(t, gemini)...), windowsOf(t, thirdParty)...)
	ws = append(append(ws, windowsOf(t, uiAccountRow(t, body, "codex-a"))...), windowsOf(t, uiAccountRow(t, body, "reset-a"))...)
	for _, w := range ws {
		blocked := strings.Contains(w.text, "until")
		bars := append(named(w.markup, "meter"), named(w.markup, "progress")...)
		pos := strings.Index(body, w.markup) + strings.Index(w.markup, bars[0])
		red := slices.ContainsFunc(barColours(rules, all, body, pos), func(v string) bool { return strings.Contains(v, "--bad") })
		if red != blocked {
			t.Errorf("the bar of window %q is drawn in the limit colour: %v, want %v", w.text, red, blocked)
		}
	}
}

// barColours are the colours the stylesheet gives the bar whose start tag is at offset at of body: its own color,
// background and accent-color, and the background of its value (::-webkit-meter-*-value, ::-moz-meter-bar,
// ::-webkit-progress-value, ::-moz-progress-bar). A rule naming a vendor pseudo-element counts only as its rule's one
// selector, since a browser drops a whole selector list naming a pseudo-element it does not know.
func barColours(rules []cssRule, all []htmlTag, body string, at int) []string {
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
	var out []string
	for _, r := range rules {
		for _, sel := range r.selectors {
			base, pseudo, isPseudo := strings.Cut(sel, "::")
			if isPseudo && (len(r.selectors) != 1 || !strings.Contains(pseudo, "meter") && !strings.Contains(pseudo, "progress")) {
				continue
			}
			if !selects(base, self, around) {
				continue
			}
			for _, prop := range []string{"color", "background", "background-color", "accent-color"} {
				if v, ok := r.decls[prop]; ok {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// TestUIAResetWindowShowsZeroUsedAndStays pins AC-2's reset window: a window whose reset passed before the read
// shows as reset at 0 % used, whatever it said (a rejection at 100 %, a share of 70 %), and never disappears; the
// account is available, and its window still ahead keeps its share.
func TestUIAResetWindowShowsZeroUsedAndStays(t *testing.T) {
	_, body := windowsFixture(t)
	row := uiAccountRow(t, body, "reset-a")
	want(t, rowState(t, row), wordAvailable)
	ws := windowsOf(t, row)
	wantWindows(t, cliWindows{"reset-a", []string{"5h", "Opus week", "week"}, []float64{0, 0, 20},
		[][]string{{"0%", "reset"}, {"0%", "reset"}, {"20%", "resets in 3d"}}}, ws)
	hides(t, visible(row), "100%", "70%", "until", "limited", "no data")
}

// TestUIWindowLabelsNameTheirSpan pins AC-2's labels: each window reads its own name in words, its span first mapped
// (five_hour and 5h read 5h, seven_day and weekly read week), a qualifier after the span capitalised before it
// (seven_day_opus reads Opus week), an unknown name its words; never a raw window id. Within a row the plain week
// is the last window, after the qualified one.
func TestUIWindowLabelsNameTheirSpan(t *testing.T) {
	_, body := windowsFixture(t)
	for _, c := range []struct {
		account, window, label string
		share                  float64
	}{
		{"labels-a", "five_hour", "5h", 10},
		{"labels-a", "seven_day", "week", 20},
		{"labels-a", "seven_day_opus", "Opus week", 30},
		{"labels-b", "5h", "5h", 40},
		{"labels-b", "weekly", "week", 50},
		{"labels-b", "monthly_requests", "monthly requests", 60},
	} {
		row := uiAccountRow(t, body, c.account)
		ws := windowsOf(t, row)
		i := slices.IndexFunc(ws, func(w shownWindow) bool { return w.pct == c.share })
		if i < 0 {
			t.Errorf("%s shows no window of %s (the bar at %v%%): %q", c.account, c.window, c.share, labelsOf(ws))
			continue
		}
		want(t, ws[i].label, c.label)
		shows(t, ws[i].text, strconv.FormatFloat(c.share, 'f', -1, 64)+"%")
		hides(t, visible(row), "_", "weekly")
	}
	want(t, strings.Join(labelsOf(windowsOf(t, uiAccountRow(t, body, "labels-a"))), ","), "5h,Opus week,week")
	if got := labelsOf(windowsOf(t, uiAccountRow(t, body, "labels-b"))); len(got) == 0 || got[len(got)-1] != "week" {
		t.Errorf("labels-b's windows read %q, want the plain week last", got)
	}
}

// TestUIAccountColumnsShareOneTemplateOnADesktop pins AC-1 at a 1280 px viewport: the header row (class `acc-head`),
// every account row and every pool sub-row is a grid on one and the same column template, whose last column is the
// flexible one; the last cell of each holds every window of its row and is right-aligned, the header's last cell is
// the only place "used" is said; a pool sub-row names its pool in its account cell (class `acc-name`), the one cell
// indented.
func TestUIAccountColumnsShareOneTemplateOnADesktop(t *testing.T) {
	f, body := windowsFixture(t)
	css := get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String()
	rules := rulesAt(css, 1280)
	all := tokens(body)
	block := byID(t, body, "accounts")
	heads := withClass(block, "acc-head")
	if len(heads) != 1 {
		t.Fatalf("the accounts block holds %d header rows, want 1:\n%s", len(heads), block)
	}
	head := children(heads[0])
	if len(head) == 0 || !strings.Contains(visible(head[len(head)-1]), "used") {
		t.Errorf("the header's last cell does not say used: %q", visible(heads[0]))
	}
	if n := strings.Count(visible(block), "used"); n != 1 {
		t.Errorf("the accounts block says used %d times, want once, in its header", n)
	}
	rows := append(append(slices.Clone(heads), withClass(block, "account")...), withClass(block, "pool")...)
	template := ""
	for _, row := range rows {
		pos := strings.Index(body, row)
		if d := last(styled(rules, all, body, pos, "display")); d != "grid" {
			t.Errorf("at 1280 px the row %q displays %q, want grid", visible(row), d)
		}
		cols := last(styled(rules, all, body, pos, "grid-template-columns"))
		if template == "" {
			template = cols
		}
		if cols == "" || cols != template {
			t.Errorf("at 1280 px the row %q has the columns %q, want the one template %q", visible(row), cols, template)
		}
		cells := children(row)
		if len(cells) == 0 {
			t.Errorf("the row %q holds no cell", visible(row))
			continue
		}
		windows := cells[len(cells)-1]
		if n := len(withClass(row, "win")); n != len(withClass(windows, "win")) {
			t.Errorf("the row %q holds %d windows, yet its last cell only %d", visible(row), n, len(withClass(windows, "win")))
		}
		cellAt := pos + strings.LastIndex(row, windows)
		aligned := last(styled(rules, all, body, cellAt, "justify-content")) + last(styled(rules, all, body, cellAt, "text-align"))
		if !strings.Contains(aligned, "end") && !strings.Contains(aligned, "right") {
			t.Errorf("the windows cell of %q is not right-aligned (justify-content, text-align %q)", visible(row), aligned)
		}
		tracks := gridTracks(resolveVar(rules, cols))
		if len(tracks) == 0 || !strings.Contains(tracks[len(tracks)-1], "fr") {
			t.Errorf("the column template %q (%q) does not end in a flexible column", cols, tracks)
		}
		if len(cells) != len(tracks) {
			if place := last(styled(rules, all, body, cellAt, "grid-column")); !strings.Contains(place, "-1") &&
				!strings.HasPrefix(place, "-2") && place != strconv.Itoa(len(tracks)) {
				t.Errorf("the row %q has %d cells for %d columns and does not place its windows in the last (grid-column %q)",
					visible(row), len(cells), len(tracks), place)
			}
		}
	}
	for _, line := range withClass(block, "pool") {
		pos := strings.Index(body, line)
		if indented(rules, all, body, pos) {
			t.Errorf("the pool sub-row %q is indented as a whole; only its account cell may be", visible(line))
		}
		names := withClass(line, "acc-name")
		if len(names) != 1 {
			t.Errorf("the pool sub-row %q holds %d account cells, want one naming its pool", visible(line), len(names))
			continue
		}
		if !indented(rules, all, body, pos+strings.Index(line, names[0])) {
			t.Errorf("the pool sub-row's account cell %q is not indented", visible(names[0]))
		}
		for _, cell := range children(line) {
			if cell != names[0] && indented(rules, all, body, pos+strings.Index(line, cell)) {
				t.Errorf("the pool sub-row's cell %q is indented; only its account cell may be", visible(cell))
			}
		}
	}
}

// children are the element children of the element el, in order.
func children(el string) []string {
	all := tokens(el)
	var out []string
	end := 0
	for _, k := range all[min(1, len(all)):] {
		if k.closing || k.start < end {
			continue
		}
		c := outer(el, all, k)
		out = append(out, c)
		end = k.start + len(c)
	}
	return out
}

// indented reports whether a rule moves the element at offset at of body right of its box's start.
func indented(rules []cssRule, all []htmlTag, body string, at int) bool {
	for _, prop := range []string{"padding-left", "margin-left", "text-indent", "padding-inline-start", "margin-inline-start"} {
		switch v := last(styled(rules, all, body, at, prop)); v {
		case "", "0", "0px", "0em", "0rem", "auto":
		default:
			return true
		}
	}
	return false
}

// resolveVar is value with a leading var(--name) replaced by the last value a rule gives that custom property.
func resolveVar(rules []cssRule, value string) string {
	name, ok := strings.CutPrefix(value, "var(")
	if !ok {
		return value
	}
	name, _, _ = strings.Cut(name, ")")
	name, _, _ = strings.Cut(name, ",")
	out := value
	for _, r := range rules {
		if v, ok := r.decls[strings.TrimSpace(name)]; ok {
			out = v
		}
	}
	return out
}

// gridTracks are a column template's tracks: its words outside parentheses.
func gridTracks(template string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range template + " " {
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ' ' && depth == 0:
			if w := strings.TrimSpace(template[start:i]); w != "" {
				out = append(out, w)
			}
			start = i + 1
		}
	}
	return out
}

// TestUIAccountsWrapOnAPhone pins AC-3 at a 390 px phone: every account row and pool sub-row may break across lines
// (a grid, a flex row that wraps, or a block whose white-space wraps); below its first line the windows cell takes
// the row's full width and holds each window on a line of its own; the header row shows only its windows cell.
func TestUIAccountsWrapOnAPhone(t *testing.T) {
	f, body := windowsFixture(t)
	css := get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String()
	rules := rulesAt(css, phonePx)
	all := tokens(body)
	block := byID(t, body, "accounts")
	rows := append(withClass(block, "account"), withClass(block, "pool")...)
	for _, row := range rows {
		pos := strings.Index(body, row)
		display := last(styled(rules, all, body, pos, "display"))
		switch display {
		case "flex", "inline-flex":
			wrap := last(append(styled(rules, all, body, pos, "flex-wrap"), styled(rules, all, body, pos, "flex-flow")...))
			if !strings.Contains(wrap, "wrap") || strings.Contains(wrap, "nowrap") {
				t.Errorf("at %d px the row %q is a flex row that does not wrap (flex-wrap %q)", phonePx, visible(row), wrap)
			}
		case "grid", "inline-grid":
		default:
			if v := last(styled(rules, all, body, pos, "white-space")); oneLine(v) {
				t.Errorf("at %d px the row %q displays %q and keeps white-space %s", phonePx, visible(row), display, v)
			}
		}
		cells := children(row)
		if len(withClass(row, "win")) == 0 || len(cells) == 0 {
			continue
		}
		cell := cells[len(cells)-1]
		cellAt := pos + strings.LastIndex(row, cell)
		if !fullLine(rules, all, body, cellAt, pos) {
			t.Errorf("at %d px the windows of %q do not take the row's full width", phonePx, visible(row))
		}
		for _, w := range withClass(cell, "win") {
			if !fullLine(rules, all, body, cellAt+strings.Index(cell, w), cellAt) {
				t.Errorf("at %d px the window %q does not sit on a line of its own", phonePx, visible(w))
			}
		}
	}
	heads := withClass(block, "acc-head")
	if len(heads) != 1 {
		t.Fatalf("the accounts block holds %d header rows, want 1", len(heads))
	}
	cells, pos := children(heads[0]), strings.Index(body, heads[0])
	for i, cell := range cells {
		hidden := last(styled(rules, all, body, pos+strings.Index(heads[0], cell), "display")) == "none"
		if hidden != (i < len(cells)-1) {
			t.Errorf("at %d px the header cell %q is hidden: %v, want only the windows cell shown", phonePx, visible(cell), hidden)
		}
	}
}

// fullLine reports whether the element at offset at of body takes a line of its own across its parent at offset
// parentAt: a full-width basis or width, a grid cell spanning every column, or a block-level box in a block parent,
// a one-column grid or a column flex box.
func fullLine(rules []cssRule, all []htmlTag, body string, at, parentAt int) bool {
	for _, prop := range []string{"flex", "flex-basis", "width", "grid-column"} {
		v := last(styled(rules, all, body, at, prop))
		if strings.Contains(v, "100%") || prop == "grid-column" && (strings.Contains(v, "-1") || strings.Contains(v, "span")) {
			return true
		}
	}
	self := last(styled(rules, all, body, at, "display"))
	switch parent := last(styled(rules, all, body, parentAt, "display")); parent {
	case "block", "":
		return self == "block" || self == "flex" || self == "grid"
	case "grid":
		return len(gridTracks(resolveVar(rules, last(styled(rules, all, body, parentAt, "grid-template-columns"))))) <= 1
	case "flex":
		flow := last(styled(rules, all, body, parentAt, "flex-direction")) + last(styled(rules, all, body, parentAt, "flex-flow"))
		return strings.Contains(flow, "column")
	}
	return false
}
