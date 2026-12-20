package step12_test

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 74008: the screen shows the accounts in one block, #accounts, apart from the status line, so the owner reads on a
// phone at a glance what can work now and when the rest comes back. One row (class `account`) per configured account
// names it once and its CLI, one status word in its own colour (working while a run holding an agent slot is routed to
// it, available, limited until the time its blocks end, off, signed out), its 24 h cost on the same row, none when that
// is zero, and (task 77171) every limit window it has as a bar of its own with its label, percent used and reset. Rows go usable first (working,
// then available, each in config order), then limited ones soonest back first; off and signed-out accounts, whose
// numbers are stale, follow behind one "N off" disclosure (#accounts-off) with no bar. A block whose end has passed is
// never a limit (AC-2). No raw window id, fake 0 % or "—" is ever shown.

// accountRows are the rows of the accounts block, the collapsed ones included, in page order.
func accountRows(t *testing.T, body string) []string {
	t.Helper()
	return withClass(byID(t, body, "accounts"), "account")
}

// uiAccountRow is the one row of the accounts block naming account.
func uiAccountRow(t *testing.T, body, account string) string {
	t.Helper()
	var found []string
	for _, row := range accountRows(t, body) {
		if slices.Contains(rowWords(row), account) {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d account rows name %s, want 1:\n%s", len(found), account, byID(t, body, "accounts"))
	}
	return found[0]
}

// rowState is the text of the row's one status element (class `state`), trimmed.
func rowState(t *testing.T, row string) string {
	t.Helper()
	states := withClass(row, "state")
	if len(states) != 1 {
		t.Fatalf("row holds %d status elements, want one: %s", len(states), row)
	}
	return strings.Join(strings.Fields(visible(states[0])), " ")
}

// rowWords are the visible words of markup as keys read: an account id, a CLI, a window name.
func rowWords(markup string) []string { return strings.FieldsFunc(visible(markup), notKeyRune) }

// notKeyRune splits text into the words a key can be: an account id or a
// window name.
func notKeyRune(r rune) bool {
	isKey := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
	return !isKey
}

// observe stores windows as account's current quota, observed at observedAt by run n's end, which reported invs. That
// run ended failed, so the account has no successful turn (task 23752): these rows read only what the windows say.
func observe(t *testing.T, f *fixture, account string, n int, observedAt string, windows []object, invs ...invSeed) {
	t.Helper()
	f.finished(t, n/10, "execute", "failed", "transient", 5, observedAt, invs...)
	write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", account, id(n))
	for _, w := range windows {
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
 VALUES(?,'default',?,?,?,?,?,'turn',?)`, account, w["window"], w["status"], w["used_pct"], w["resets_at"], observedAt, id(n))
	}
}

// shownWindow is one limit window a row shows (class `win`): its label (class `win-label`), its bar's share in
// percent, its visible text and its markup.
type shownWindow struct {
	label, text, markup string
	pct                 float64
}

// windowsOf are the windows markup shows, in page order. Every bar in markup belongs to one window, and every window
// holds one label and one bar.
func windowsOf(t *testing.T, markup string) []shownWindow {
	t.Helper()
	var out []shownWindow
	for _, w := range withClass(markup, "win") {
		labels, bars := withClass(w, "win-label"), append(named(w, "meter"), named(w, "progress")...)
		if len(labels) != 1 || len(bars) != 1 {
			t.Errorf("window %q holds %d labels and %d bars, want one of each: %s", visible(w), len(labels), len(bars), w)
			continue
		}
		out = append(out, shownWindow{label: spaced(visible(labels[0])), text: spaced(visible(w)), markup: w, pct: barShare(t, bars[0])})
	}
	if n := len(named(markup, "meter")) + len(named(markup, "progress")); n != len(out) {
		t.Errorf("%d bars, yet %d windows: a bar outside a window: %s", n, len(out), markup)
	}
	return out
}

// spaced is text with its runs of white space made one space, trimmed.
func spaced(text string) string { return strings.Join(strings.Fields(text), " ") }

// barShare is the share one bar (a <meter> or <progress>) shows, in percent of its max (1 when it states none),
// rounded to hundredths so value=57 max=100 reads 57, not the float quotient 56.99999999999999.
func barShare(t *testing.T, bar string) float64 {
	t.Helper()
	attrs := startOf(t, bar).attrs
	value, err := strconv.ParseFloat(attrs["value"], 64)
	if err != nil {
		t.Errorf("bar value %q is no number: %s", attrs["value"], bar)
	}
	limit := 1.0
	if raw, ok := attrs["max"]; ok {
		if limit, err = strconv.ParseFloat(raw, 64); err != nil || limit <= 0 {
			t.Errorf("bar max %q is no positive number: %s", raw, bar)
		}
	}
	return math.Round(value/limit*10000) / 100
}

// labelsOf and sharesOf are the windows' labels and bar shares, in page order.
func labelsOf(ws []shownWindow) []string {
	out := []string{}
	for _, w := range ws {
		out = append(out, w.label)
	}
	return out
}

func sharesOf(ws []shownWindow) []float64 {
	out := []float64{}
	for _, w := range ws {
		out = append(out, w.pct)
	}
	return out
}

// stateNow is the instant the state fixture is read at: three hours after epoch.
var stateNow = 3 * time.Hour

// The status words a row leads with.
const (
	wordWorking   = "working"
	wordAvailable = "available"
	wordLimited   = "limited until"
	wordOff       = "off"
	wordSignedOut = "signed out"
)

// rowCase is one configured account of the state fixture and what its row must read.
type rowCase struct {
	account string
	cli     contract.CLI
	// observed is when its windows were observed, empty for an account never observed.
	observed string
	windows  []object
	// cost is the 24 h cost its observing run reported, nil for one that reported none.
	cost any
	// working routes a running execute run, which holds an agent slot, to the account.
	working bool
	// state is the status word its row leads with; until is the instant a limited row's blocks end.
	state, until string
	// labels and bars are the labels and bar shares of the windows its row shows, in order; none for a row with no
	// window to show.
	labels         []string
	bars           []float64
	shows, hidden  []string
	off, signedOut bool
}

// collapsed reports whether the row sits behind the "N off" disclosure.
func (c rowCase) collapsed() bool { return c.state == wordOff || c.state == wordSignedOut }

// stateCases cover each state a row can be in, read at plus(stateNow), in config order.
func stateCases() []rowCase {
	recent := plus(stateNow - 10*time.Minute)
	return []rowCase{
		{account: "codex-fresh", cli: contract.CLICodex, observed: recent, cost: "1.5", windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 12, "resets_at": plus(stateNow + time.Hour)},
			{"window": "seven_day", "status": "allowed", "used_pct": 63, "resets_at": plus(stateNow + 3*24*time.Hour)},
		}, state: wordAvailable, labels: []string{"5h", "week"}, bars: []float64{12, 63},
			shows: []string{"12%", "resets in 1h", "63%", "resets in 3d", "$1.50"}, hidden: []string{"no data", "limited", "until"}},
		{account: "codex-stale", cli: contract.CLICodex, observed: epoch, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 30, "resets_at": plus(stateNow + 2*time.Hour)},
		}, state: wordAvailable, labels: []string{"5h"}, bars: []float64{30}, shows: []string{"30%", "resets in 2h", "3h ago"},
			hidden: []string{"no data", "limited"}},
		{account: "codex-off", cli: contract.CLICodex, off: true, observed: recent, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 20, "resets_at": plus(stateNow + time.Hour)},
		}, state: wordOff, hidden: []string{"limited", "20%", "resets"}},
		{account: "codex-limit-later", cli: contract.CLICodex, observed: recent, windows: []object{
			{"window": "five_hour", "status": "rejected", "used_pct": 100, "resets_at": plus(stateNow + 2*time.Hour)},
		}, state: wordLimited, until: plus(stateNow + 2*time.Hour), labels: []string{"5h"}, bars: []float64{100},
			shows: []string{"100%"}, hidden: []string{"limit reached"}},
		{account: "codex-limit", cli: contract.CLICodex, observed: recent, windows: []object{
			{"window": "five_hour", "status": "rejected", "used_pct": 100, "resets_at": plus(stateNow + 30*time.Minute)},
			{"window": "seven_day", "status": "allowed", "used_pct": 57, "resets_at": plus(stateNow + 3*24*time.Hour)},
		}, state: wordLimited, until: plus(stateNow + 30*time.Minute), labels: []string{"5h", "week"}, bars: []float64{100, 57},
			shows: []string{"100%", "57%", "resets in 3d"}, hidden: []string{"limit reached"}},
		// Task 78203 AC-1: a generic block whose time has passed is not a window and is not shown at all.
		{account: "codex-reset-passed", cli: contract.CLICodex, observed: epoch, windows: []object{
			{"window": "limit", "status": "rejected", "used_pct": nil, "resets_at": plus(time.Hour)},
		}, state: wordAvailable, shows: []string{"no data", "3h ago"}, hidden: []string{"limit", "%", "until"}},
		{account: "codex-old-rejection", cli: contract.CLICodex, observed: epoch, windows: []object{
			{"window": "limit", "status": "rejected", "used_pct": nil, "resets_at": nil},
		}, state: wordAvailable, shows: []string{"no data", "3h ago"}, hidden: []string{"limit", "%"}},
		{account: "agy-never", cli: contract.CLIAgy,
			state: wordAvailable, shows: []string{"no data"}, hidden: []string{"ago", "%", "limit"}},
		{account: "codex-signed-out", cli: contract.CLICodex, signedOut: true, state: wordSignedOut},
		// Task 77171 AC-2: a window whose reset passed shows as reset, 0 % used, and never disappears, whatever it said.
		{account: "codex-block-ended", cli: contract.CLICodex, observed: recent, windows: []object{
			{"window": "five_hour", "status": "rejected", "used_pct": 100, "resets_at": plus(stateNow - time.Minute)},
		}, state: wordAvailable, labels: []string{"5h"}, bars: []float64{0}, shows: []string{"0%", "reset"},
			hidden: []string{"limit", "until", "100%"}},
		{account: "codex-working", cli: contract.CLICodex, observed: recent, working: true, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 40, "resets_at": plus(stateNow + time.Hour)},
		}, state: wordWorking, labels: []string{"5h"}, bars: []float64{40}, shows: []string{"40%", "resets in 1h"},
			hidden: []string{"limited", "no data"}},
	}
}

// shownOrder is the page order of the state fixture's rows: working, then available in config order, then limited
// soonest back first, then the collapsed off and signed-out rows in config order.
var shownOrder = []string{
	"codex-working",
	"codex-fresh", "codex-stale", "codex-reset-passed", "codex-old-rejection", "agy-never", "codex-block-ended",
	"codex-limit", "codex-limit-later",
	"codex-off", "codex-signed-out",
}

// stateFixture configures the accounts of stateCases with their observations, runs, switches and alerts, and renders
// the screen at plus(stateNow).
func stateFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := setup(t)
	base := f.cfg.Routing.Accounts[0]
	f.cfg.Routing.Accounts = nil
	cases := stateCases()
	for _, c := range cases {
		a := base
		a.ID, a.CLI = contract.Key(c.account), c.cli
		a.TokenFile = contract.AbsPath("/home/fixture/.config/faro/" + c.account + "/auth.json")
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, a)
	}
	for i, c := range cases {
		if c.observed != "" {
			var invs []invSeed
			if c.cost != nil {
				invs = costs(c.cost)
			}
			observe(t, f, c.account, (20+i)*10, c.observed, c.windows, invs...)
		}
		if c.working {
			n := 90 + i
			f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
			f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: "execute", state: "running", routed: true,
				started: plus(stateNow - 5*time.Minute), account: c.account})
		}
		if c.off {
			post(t, f.writes(f.engine(at(epoch))), "/v1/switches", switchBody("off-"+c.account, "account_off", 1, c.account, "shared"), http.StatusOK)
		}
		if c.signedOut {
			must(t, f.engine(at(epoch)).RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, c.account))
		}
	}
	return f, page(t, f.screen(at(plus(stateNow))), "/ui/", http.StatusOK)
}

// TestUIAccountsUsableFirstThenLimitedSoonestThenOffCollapsed pins AC-3's block: one row per configured account, apart
// from the status line, each naming its account once and its CLI and no window by its id; usable rows first (working,
// then available), then limited rows soonest back first, then the off and signed-out rows inside one #accounts-off
// disclosure whose summary reads "2 off". A screen with no such account has no disclosure.
func TestUIAccountsUsableFirstThenLimitedSoonestThenOffCollapsed(t *testing.T) {
	_, body := stateFixture(t)
	cases := stateCases()
	rows := accountRows(t, body)
	if len(rows) != len(cases) {
		t.Fatalf("the accounts block holds %d rows, want one per account (%d):\n%s", len(rows), len(cases), byID(t, body, "accounts"))
	}
	var order []string
	for _, row := range rows {
		for _, c := range cases {
			if slices.Contains(rowWords(row), c.account) {
				order = append(order, c.account)
			}
		}
	}
	if !slices.Equal(order, shownOrder) {
		t.Errorf("rows read in the order\n%q, want\n%q", order, shownOrder)
	}
	for _, c := range cases {
		row := uiAccountRow(t, body, c.account)
		words := rowWords(row)
		if n := len(slices.DeleteFunc(slices.Clone(words), func(w string) bool { return w != c.account })); n != 1 {
			t.Errorf("the row names %s %d times, want it once: %q", c.account, n, visible(row))
		}
		if !slices.Contains(words, string(c.cli)) {
			t.Errorf("row of %s does not name its CLI %s: %q", c.account, c.cli, visible(row))
		}
		hides(t, visible(row), "_", "five_hour", "seven_day", "—")
	}

	accounts := byID(t, body, "accounts")
	off := byID(t, accounts, "accounts-off")
	if name := startOf(t, off).name; name != "details" {
		t.Errorf("#accounts-off is a <%s>, want a <details> disclosure", name)
	}
	summary := named(off, "summary")
	if len(summary) != 1 {
		t.Fatalf("#accounts-off holds %d summaries, want 1: %s", len(summary), off)
	}
	want(t, strings.Join(strings.Fields(visible(summary[0])), " "), "2 off")
	for _, c := range cases {
		inside := slices.Contains(rowWords(off), c.account)
		if inside != c.collapsed() {
			t.Errorf("row of %s sits inside #accounts-off: %v, want %v", c.account, inside, c.collapsed())
		}
	}

	line := withClass(byID(t, body, "health"), "health-line")
	if len(line) != 1 {
		t.Fatalf("the header holds %d status lines, want 1", len(line))
	}
	for _, c := range cases {
		if slices.Contains(rowWords(line[0]), c.account) {
			t.Errorf("the status line still names account %s: %q", c.account, visible(line[0]))
		}
	}

	if plain := page(t, setup(t).screen(at(epoch)), "/ui/", http.StatusOK); strings.Contains(plain, `id="accounts-off"`) {
		t.Errorf("a screen with no off or signed-out account holds #accounts-off:\n%s", byID(t, plain, "accounts"))
	}
}

// TestUIAccountRowStates pins each row's reading: one status word (working, available, limited until the local time
// its blocks end in a <time> the browser can localize, off, signed out); every window it has as its own labelled bar
// with its percent and reset, in span order (a stale one with its observation's age, one whose reset passed at 0 %);
// no data where no window holds a share, with no bar and no percent; no bar on a collapsed row, whose numbers are
// stale; the 24 h cost on the row when it is not zero and no "$" when it is; and no pool line under an account with
// one pool.
func TestUIAccountRowStates(t *testing.T) {
	_, body := stateFixture(t)
	for _, c := range stateCases() {
		t.Run(c.account, func(t *testing.T) {
			row := uiAccountRow(t, body, c.account)
			text := visible(row)
			shows(t, text, c.shows...)
			hides(t, text, c.hidden...)
			state := rowState(t, row)
			if c.state == wordLimited {
				if !strings.HasPrefix(state, wordLimited+" ") {
					t.Errorf("row's status reads %q, want %q and its time", state, wordLimited)
				}
				localTime(t, withClass(row, "state")[0], c.until)
			} else if state != c.state {
				t.Errorf("row's status reads %q, want %q", state, c.state)
			}
			ws := windowsOf(t, row)
			if got := labelsOf(ws); !slices.Equal(got, c.labels) && (len(got) > 0 || len(c.labels) > 0) {
				t.Errorf("row shows the windows %q, want %q: %s", got, c.labels, row)
			}
			if got := sharesOf(ws); !slices.Equal(got, c.bars) && (len(got) > 0 || len(c.bars) > 0) {
				t.Errorf("row's bars show %v%%, want %v%%: %s", got, c.bars, row)
			}
			spend := withClass(row, "acc-spend")
			if c.cost == nil {
				hides(t, text, "$")
			} else if len(spend) != 1 || !strings.Contains(visible(spend[0]), "$") {
				t.Errorf("row holds %d cost elements, want its one cost on the row: %s", len(spend), row)
			}
			if tail, _ := accountTail(t, body, c.account); len(withClass(tail, "pool")) != 0 {
				t.Errorf("a one-pool account shows a pool line under its row:\n%s", tail)
			}
		})
	}
}

// localTime checks that markup holds one <time> of the instant until (a block's end, a health check): its datetime that
// instant, marked data-local for the browser to show in its own zone, and the server's text naming its local hour and
// minute.
func localTime(t *testing.T, markup, until string) {
	t.Helper()
	times := named(markup, "time")
	if len(times) != 1 {
		t.Fatalf("%q holds %d <time> elements, want one of %s", visible(markup), len(times), until)
	}
	attrs := startOf(t, times[0]).attrs
	if got, err := time.Parse(time.RFC3339Nano, attrs["datetime"]); err != nil || !got.Equal(instant(until)) {
		t.Errorf("<time datetime=%q>, want the instant %s", attrs["datetime"], until)
	}
	if _, ok := attrs["data-local"]; !ok {
		t.Errorf("<time> is not marked data-local for the browser to localize: %s", times[0])
	}
	shows(t, visible(times[0]), instant(until).Local().Format("15:04"))
}

// TestUIABlockThatEndedAMinuteAgoReadsAvailable pins AC-2: a rejected window whose reset passed a minute before the
// read is no limit anywhere: the row reads available, says neither limited nor until, is not red and has no pool line
// repeating the old block.
func TestUIABlockThatEndedAMinuteAgoReadsAvailable(t *testing.T) {
	f, body := stateFixture(t)
	row := uiAccountRow(t, body, "codex-block-ended")
	want(t, rowState(t, row), wordAvailable)
	tail, _ := accountTail(t, body, "codex-block-ended")
	hides(t, visible(row+tail), "limit", "until")
	rules := cssRules(get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String())
	if hasRed(rules, tokens(body), body, row, strings.Index(body, row)) {
		t.Errorf("the row of a block that ended is drawn in red: %s", row)
	}
}

// TestUIAccountRowIsOneLineAndOnlyALimitIsRed pins the rows' look at a 1280 px viewport in HQ: a row never wraps (one
// flex or grid line that does not wrap, or white-space nowrap); only a limited row is drawn in the page's red
// (var(--bad)); a working account's status is teal (var(--teal)); an off or signed-out one is muted (var(--wait)).
func TestUIAccountRowIsOneLineAndOnlyALimitIsRed(t *testing.T) {
	f, body := stateFixture(t)
	rules := cssRules(get(t, f.screen(at(epoch)), "/ui/static/faro.css", token).Body.String())
	all := tokens(body)
	for _, c := range stateCases() {
		row := uiAccountRow(t, body, c.account)
		offset := strings.Index(body, row)
		last := func(prop string) string {
			v := styled(rules, all, body, offset, prop)
			if len(v) == 0 {
				return ""
			}
			return v[len(v)-1]
		}
		wraps := func(v string) bool { return strings.Contains(v, "wrap") && !strings.Contains(v, "nowrap") }
		display, space := last("display"), last("white-space")
		lined := (strings.Contains(display, "flex") || strings.Contains(display, "grid")) && !wraps(last("flex-wrap")) && !wraps(last("flex-flow"))
		if !lined && space != "nowrap" {
			t.Errorf("row of %s may wrap: display %q, flex-wrap %q, flex-flow %q, white-space %q", c.account, display, last("flex-wrap"), last("flex-flow"), space)
		}
		if red := hasRed(rules, all, body, row, offset); red != (c.state == wordLimited) {
			t.Errorf("row of %s (%s) is drawn in red: %v, want %v: %s", c.account, c.state, red, c.state == wordLimited, row)
		}
		colour := ""
		switch c.state {
		case wordWorking:
			colour = "--teal"
		case wordOff, wordSignedOut:
			colour = "--wait"
		}
		if colour == "" {
			continue
		}
		var state htmlTag
		for _, k := range tokens(row) {
			if !k.closing && k.hasClass("state") {
				state = k
			}
		}
		colours := append(styled(rules, all, body, offset, "color"), styled(rules, all, body, offset+state.start, "color")...)
		if !slices.ContainsFunc(colours, func(v string) bool { return strings.Contains(v, colour) }) {
			t.Errorf("row of %s (%s) is not coloured var(%s): colours %q", c.account, c.state, colour, colours)
		}
	}
}

// styled is the value every rule selecting the element whose start tag is at offset at of body
// gives prop, in stylesheet order. Unlike applied, every ancestor compound of a selector (class,
// id, tag) must match one of the element's real ancestors, so a rule for another row's state
// never counts for this one.
func styled(rules []cssRule, all []htmlTag, body string, at int, prop string) []string {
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
		v, ok := r.decls[prop]
		if ok && slices.ContainsFunc(r.selectors, func(sel string) bool { return selects(sel, self, around) }) {
			out = append(out, v)
		}
	}
	return out
}

// selects reports whether selector selects self among the ancestors around: its last compound
// matches self, and each earlier compound one of around.
func selects(selector string, self htmlTag, around []htmlTag) bool {
	parts := strings.FieldsFunc(selector, func(r rune) bool {
		return r == ' ' || r == '>' || r == '+' || r == '~' || r == '\n' || r == '\t'
	})
	if len(parts) == 0 || !(element{tag: self}).compound(parts[len(parts)-1]) {
		return false
	}
	for _, part := range parts[:len(parts)-1] {
		if !slices.ContainsFunc(around, func(k htmlTag) bool { return element{tag: k}.compound(part) }) {
			return false
		}
	}
	return true
}
