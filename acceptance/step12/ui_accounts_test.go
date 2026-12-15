package step12_test

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 15832: the screen shows the accounts in one block, #accounts, apart from the status line:
// one row (class `account`) per configured account, in config order. A row names the account
// once and its CLI, and draws from /v1/quota its most constraining window (the highest share
// used among the windows whose reset has not passed) as a bar (a meter or progress element)
// with its percent and "resets in", and its state: off, signed out, limit reached until the
// local time a rejected window resets, or no data (with the last observation's age when there
// was one) where no window holds a share. No raw window id, fake 0 % or "—" is ever shown.

// accountRows are the rows of the accounts block.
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

// rowWords are the visible words of markup as keys read: an account id, a CLI, a window name.
func rowWords(markup string) []string { return strings.FieldsFunc(visible(markup), notKeyRune) }

// notKeyRune splits text into the words a key can be: an account id or a
// window name.
func notKeyRune(r rune) bool {
	isKey := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
	return !isKey
}

// observe stores windows as account's current quota, observed at observedAt by run n's end. That run ended
// failed, so the account has no successful turn (task 23752): these rows read only what the windows say.
func observe(t *testing.T, f *fixture, account string, n int, observedAt string, windows []object) {
	t.Helper()
	f.finished(t, n/10, "execute", "failed", "transient", 5, observedAt)
	write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", account, id(n))
	for _, w := range windows {
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
 VALUES(?,'default',?,?,?,?,?,'turn',?)`, account, w["window"], w["status"], w["used_pct"], w["resets_at"], observedAt, id(n))
	}
}

// barPercent is the share the row's one bar shows, in percent; false when the row has no bar.
func barPercent(t *testing.T, row string) (float64, bool) {
	t.Helper()
	bars := append(named(row, "meter"), named(row, "progress")...)
	if len(bars) == 0 {
		return 0, false
	}
	if len(bars) > 1 {
		t.Errorf("row holds %d bars, want one: %s", len(bars), row)
	}
	attrs := startOf(t, bars[0]).attrs
	value, err := strconv.ParseFloat(attrs["value"], 64)
	if err != nil {
		t.Errorf("bar value %q is no number: %s", attrs["value"], bars[0])
	}
	limit := 1.0
	if raw, ok := attrs["max"]; ok {
		if limit, err = strconv.ParseFloat(raw, 64); err != nil || limit <= 0 {
			t.Errorf("bar max %q is no positive number: %s", raw, bars[0])
		}
	}
	return value / limit * 100, true
}

// stateNow is the instant the state fixture is read at: three hours after epoch.
var stateNow = 3 * time.Hour

// rowCase is one configured account of the state fixture and what its row must read.
type rowCase struct {
	account string
	cli     contract.CLI
	// observed is when its windows were observed, empty for an account never observed.
	observed string
	windows  []object
	// pct is the percent its bar and text show, 0 for a row with no bar.
	pct            int
	shows, hidden  []string
	limit, muted   bool
	off, signedOut bool
}

// stateCases cover each state a row can be in, read at plus(stateNow).
func stateCases() []rowCase {
	recent := plus(stateNow - 10*time.Minute)
	return []rowCase{
		{account: "codex-fresh", cli: contract.CLICodex, observed: recent, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 12, "resets_at": plus(stateNow + time.Hour)},
			{"window": "seven_day", "status": "allowed", "used_pct": 63, "resets_at": plus(stateNow + 3*24*time.Hour)},
		}, pct: 63, shows: []string{"63%", "resets in 3d"}, hidden: []string{"12%", "no data", "limit reached"}},
		{account: "codex-stale", cli: contract.CLICodex, observed: epoch, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 30, "resets_at": plus(stateNow + 2*time.Hour)},
		}, pct: 30, shows: []string{"30%", "resets in 2h", "3h ago"}, hidden: []string{"no data", "limit reached"}},
		{account: "codex-off", cli: contract.CLICodex, off: true, muted: true, observed: recent, windows: []object{
			{"window": "five_hour", "status": "allowed", "used_pct": 20, "resets_at": plus(stateNow + time.Hour)},
		}, hidden: []string{"limit reached"}},
		{account: "codex-limit", cli: contract.CLICodex, limit: true, observed: recent, windows: []object{
			{"window": "five_hour", "status": "rejected", "used_pct": 100, "resets_at": plus(stateNow + 30*time.Minute)},
			{"window": "seven_day", "status": "allowed", "used_pct": 57, "resets_at": plus(stateNow + 3*24*time.Hour)},
		}, pct: 100, shows: []string{"limit reached", instant(plus(stateNow + 30*time.Minute)).Local().Format("15:04")}},
		{account: "codex-reset-passed", cli: contract.CLICodex, muted: true, observed: epoch, windows: []object{
			{"window": "limit", "status": "rejected", "used_pct": nil, "resets_at": plus(time.Hour)},
		}, shows: []string{"no data", "3h ago"}, hidden: []string{"limit", "%"}},
		{account: "codex-old-rejection", cli: contract.CLICodex, muted: true, observed: epoch, windows: []object{
			{"window": "limit", "status": "rejected", "used_pct": nil, "resets_at": nil},
		}, shows: []string{"no data", "3h ago"}, hidden: []string{"limit", "%"}},
		{account: "agy-never", cli: contract.CLIAgy, muted: true,
			shows: []string{"no data"}, hidden: []string{"ago", "%", "limit"}},
		{account: "codex-signed-out", cli: contract.CLICodex, signedOut: true, shows: []string{"signed out"}},
	}
}

// stateFixture configures the accounts of stateCases with their observations, switches and
// alerts, and renders the screen at plus(stateNow).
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
			observe(t, f, c.account, (20+i)*10, c.observed, c.windows)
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

// TestUIAccountsAreOneRowEach pins the block: one row per configured account in config order,
// apart from the status line, each naming its account once and its CLI, and no window by its id.
func TestUIAccountsAreOneRowEach(t *testing.T) {
	_, body := stateFixture(t)
	cases := stateCases()
	rows := accountRows(t, body)
	if len(rows) != len(cases) {
		t.Fatalf("the accounts block holds %d rows, want one per account (%d):\n%s", len(rows), len(cases), byID(t, body, "accounts"))
	}
	for i, c := range cases {
		words := rowWords(rows[i])
		if n := len(slices.DeleteFunc(slices.Clone(words), func(w string) bool { return w != c.account })); n != 1 {
			t.Errorf("row %d names %s %d times, want it once: %q", i, c.account, n, visible(rows[i]))
		}
		if !slices.Contains(words, string(c.cli)) {
			t.Errorf("row of %s does not name its CLI %s: %q", c.account, c.cli, visible(rows[i]))
		}
		hides(t, visible(rows[i]), "_", "five_hour", "seven_day", "—")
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
}

// TestUIAccountRowStates pins each row's reading: a fresh or stale account's most constraining
// window as a bar and percent with its reset (a stale one with its observation's age); an off
// account reads off; a rejected window that has not reset reads limit reached until its local
// time; a rejected window whose reset passed, or an old rejection naming no reset, and an
// account never observed read no data, with no bar and no percent.
func TestUIAccountRowStates(t *testing.T) {
	_, body := stateFixture(t)
	for _, c := range stateCases() {
		t.Run(c.account, func(t *testing.T) {
			row := uiAccountRow(t, body, c.account)
			text := visible(row)
			shows(t, text, c.shows...)
			hides(t, text, c.hidden...)
			pct, bar := barPercent(t, row)
			switch {
			case c.pct > 0 && !bar:
				t.Errorf("row shows no bar, want one at %d%%: %s", c.pct, row)
			case c.pct > 0 && pct != float64(c.pct):
				t.Errorf("row's bar shows %v%%, want %d%%: %s", pct, c.pct, row)
			case c.pct > 0:
				shows(t, text, strconv.Itoa(c.pct)+"%")
			case bar && !c.off:
				t.Errorf("row shows a bar at %v%% for an account with no share known: %s", pct, row)
			}
			words := rowWords(row)
			if slices.Contains(words, "off") != c.off {
				t.Errorf("row reads off: %v, want %v: %q", slices.Contains(words, "off"), c.off, text)
			}
			if strings.Contains(text, "signed out") != c.signedOut {
				t.Errorf("row reads signed out: %v, want %v: %q", strings.Contains(text, "signed out"), c.signedOut, text)
			}
		})
	}
}

// TestUIAccountRowIsOneLineAndOnlyALimitIsRed pins the rows' look at a 1280 px viewport in HQ:
// a row never wraps (one flex or grid line that does not wrap, or white-space nowrap), and only
// a reached limit is drawn in the page's red (var(--bad)); an off account and one with no data
// are muted, never red.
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
		if !c.limit && !c.muted {
			continue
		}
		red := false
		for _, k := range tokens(row) {
			if k.closing {
				continue
			}
			for _, prop := range []string{"color", "background", "background-color"} {
				red = red || slices.ContainsFunc(styled(rules, all, body, offset+k.start, prop), func(v string) bool { return strings.Contains(v, "--bad") })
			}
		}
		if red != c.limit {
			t.Errorf("row of %s is drawn in red: %v, want %v: %s", c.account, red, c.limit, row)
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
