package step12_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The owner reads the screen on a phone too (task 69097): an iPhone about 390 px wide, the screen inside HQ. No
// browser runs here, so the phone layout is pinned through the markup and the rules the stylesheet applies at that
// width; acceptance/uishots measures the rendered pages in a headless browser.
const (
	phonePx = 390
	// phoneBodyPx is the body's content box on the phone: its 1rem padding each side.
	phoneBodyPx = phonePx - 2*16
)

// desktopPx are widths whose layout stays the table one: the page inside HQ at a 1280 px viewport, a bare 1280 px
// laptop and the 1600 px HQ iframe.
var desktopPx = []float64{contentWidthPx, 1280, 1600}

// viewportPages are every page the UI answers, with the status each answers in fitFixture: the screen, a task page,
// the work types, the small page of a refused method and the page of an unknown path.
var viewportPages = []struct {
	method, path string
	status       int
}{
	{http.MethodGet, "/ui/", http.StatusOK},
	{http.MethodGet, "/ui/tasks/" + id(71), http.StatusOK},
	{http.MethodGet, "/ui/work-types", http.StatusOK},
	{http.MethodPost, "/ui/", http.StatusMethodNotAllowed},
	{http.MethodGet, "/ui/no-such-page", http.StatusNotFound},
}

// TestUIEveryPageDeclaresAPhoneViewport pins AC-2's viewport: every page the UI answers carries exactly one
// viewport meta of the device's width at scale 1, so a phone lays it out at its own width, not a zoomed-out
// desktop one.
func TestUIEveryPageDeclaresAPhoneViewport(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	for _, p := range viewportPages {
		r := httptest.NewRequestWithContext(t.Context(), p.method, p.path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		htmlAnswer(t, w, p.method+" "+p.path, p.status)
		var metas []htmlTag
		for _, k := range tokens(w.Body.String()) {
			if !k.closing && k.name == "meta" && k.attrs["name"] == "viewport" {
				metas = append(metas, k)
			}
		}
		if len(metas) != 1 {
			t.Errorf("%s %s carries %d viewport metas, want 1", p.method, p.path, len(metas))
			continue
		}
		var parts []string
		for part := range strings.SplitSeq(metas[0].attrs["content"], ",") {
			parts = append(parts, strings.Join(strings.Fields(part), ""))
		}
		if !slices.Contains(parts, "width=device-width") || !slices.Contains(parts, "initial-scale=1") {
			t.Errorf("%s %s's viewport is %q, want width=device-width, initial-scale=1", p.method, p.path, metas[0].attrs["content"])
		}
	}
}

// TestUITableCellsCarryTheirColumnLabel pins AC-3's stacked-row markup: every body cell of every table (Now, Queue,
// Backlog, Recent and a task's timeline, its runner column included) carries data-label, the text its column's
// header shows, so a phone can print each cell as a label: value pair once the header row is gone.
func TestUITableCellsCarryTheirColumnLabel(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	for _, c := range tableColumns {
		body := page(t, h, c.path, http.StatusOK)
		var labels []string
		for _, th := range named(named(byID(t, body, c.table), "thead")[0], "th") {
			labels = append(labels, visible(th))
		}
		s := tableOf(t, body, c.table)
		if len(s.rows) == 0 {
			t.Fatalf("%s has no rows", c.table)
		}
		var wrong []string
		for r, cells := range s.rows {
			for col, cell := range cells {
				got, ok := cell.attrs["data-label"]
				if col >= len(labels) || !ok || got == "" || got != labels[col] {
					wrong = append(wrong, "row "+strconv.Itoa(r)+" "+s.keys[min(col, len(s.keys)-1)]+": "+strconv.Quote(got))
				}
			}
		}
		if len(wrong) > 0 {
			t.Errorf("%s's cells do not carry their header's text %q as data-label: %q", c.table, labels, wrong)
		}
	}
}

// tableAround are the ids around each table and the table's own, outermost first.
var tableAround = map[string][]string{
	"now-table":     {"live", "now", "now-table"},
	"queue-table":   {"live", "queue", "queue-table"},
	"backlog-table": {"live", "backlog", "backlog-table"},
	"recent-table":  {"live", "recent", "recent-table"},
	"history-table": {"live", "history", "history-table"},
}

// boxes are the display values that lay an element out as a block of the page's width, not a table part.
var boxes = []string{"block", "flex", "grid"}

// TestUITablesStackAsCardsOnAPhone pins AC-2's tables below 640 px: at a 390 px phone every table, its body, its
// rows and its cells are blocks, not table parts, so a row is a card as wide as the page and no column is squeezed;
// the header row is hidden and each cell prints its data-label before its value; no cell, and no title link in
// one, keeps its text on one line, so a long title, id or stage text wraps by word. No rule the phone applies
// is wider than the phone's page. On the desktop (HQ at a 1280 px viewport, a laptop, the HQ iframe) none of
// this applies: the tables keep their header row and their cells stay table cells.
func TestUITablesStackAsCardsOnAPhone(t *testing.T) {
	h := fitFixture(t).screen(at(plus(time.Hour)))
	css := get(t, h, "/ui/static/faro.css", token).Body.String()
	phone := rulesAt(css, phonePx)
	for _, r := range phone {
		for _, prop := range []string{"width", "min-width"} {
			if px, ok := absolutePx(r.decls[prop]); ok && px > phoneBodyPx {
				t.Errorf("at %d px %q sets %s %s, wider than the %d px page", phonePx, r.selectors, prop, r.decls[prop], phoneBodyPx)
			}
		}
	}
	for _, c := range tableColumns {
		body := page(t, h, c.path, http.StatusOK)
		stacksAsCards(t, phone, body, c.table)
		for _, px := range desktopPx {
			staysATable(t, rulesAt(css, px), body, c.table, px)
		}
	}
}

// stacksAsCards checks one table under the phone's rules.
func stacksAsCards(t *testing.T, rules []cssRule, body, tableID string) {
	t.Helper()
	around := tableAround[tableID]
	for _, e := range []element{
		{tag: startOf(t, byID(t, body, tableID)), enclosing: around[:2]},
		{tag: htmlTag{name: "tbody", attrs: map[string]string{}}, enclosing: around},
		{tag: htmlTag{name: "tr", attrs: map[string]string{}}, enclosing: around},
	} {
		if v := last(applied(rules, e, "display")); !slices.Contains(boxes, v) {
			t.Errorf("at %d px %s's <%s> displays %q, want one of %q", phonePx, tableID, e.tag.name, v, boxes)
		}
	}
	if !headerHidden(rules, around) {
		t.Errorf("at %d px %s's header row still shows: its <thead> or <th> is neither display none nor position absolute", phonePx, tableID)
	}
	s := tableOf(t, body, tableID)
	// One row's findings name every column; later rows would only repeat them.
	for r, cells := range s.cells {
		if r > 0 && t.Failed() {
			return
		}
		for col, markup := range cells {
			cell := element{tag: s.rows[r][col], nth: col + 1, siblings: len(cells), enclosing: around}
			key := s.keys[min(col, len(s.keys)-1)]
			if v := last(applied(rules, cell, "display")); !slices.Contains(boxes, v) {
				t.Errorf("at %d px %s row %d's %s cell displays %q, want one of %q", phonePx, tableID, r, key, v, boxes)
			}
			if !printsLabel(rules, cell) {
				t.Errorf("at %d px %s row %d's %s cell prints no label: no ::before rule matching it with content attr(data-label)", phonePx, tableID, r, key)
			}
			space := last(applied(rules, cell, "white-space"))
			if oneLine(space) {
				t.Errorf("at %d px %s row %d's %s cell keeps white-space %s, so its text cannot wrap", phonePx, tableID, r, key, space)
			}
			for _, a := range named(markup, "a") {
				link := element{tag: startOf(t, a), nth: 1, siblings: 1, enclosing: around}
				if v := last(applied(rules, link, "white-space")); oneLine(v) {
					t.Errorf("at %d px %s row %d's %s link keeps white-space %s, so its text cannot wrap", phonePx, tableID, r, key, v)
				}
			}
		}
	}
}

// staysATable checks one table under a desktop width's rules: its header row shows and its cells stay cells.
func staysATable(t *testing.T, rules []cssRule, body, tableID string, px float64) {
	t.Helper()
	around := tableAround[tableID]
	if headerHidden(rules, around) {
		t.Errorf("at %.0f px %s's header row is hidden, want the desktop table", px, tableID)
	}
	table := element{tag: startOf(t, byID(t, body, tableID)), enclosing: around[:2]}
	if v := last(applied(rules, table, "display")); slices.Contains(boxes, v) {
		t.Errorf("at %.0f px %s displays %s, want the desktop table", px, tableID, v)
	}
	s := tableOf(t, body, tableID)
	for r, cells := range s.rows {
		for col, cell := range cells {
			e := element{tag: cell, nth: col + 1, siblings: len(cells), enclosing: around}
			if v := last(applied(rules, e, "display")); slices.Contains(boxes, v) {
				t.Errorf("at %.0f px %s row %d cell %d displays %s, want a table cell", px, tableID, r, col, v)
			}
		}
	}
}

// headerHidden reports whether the rules hide a table's header row: its thead or its header cells display none or
// are taken out of the flow (the visually-hidden pattern).
func headerHidden(rules []cssRule, around []string) bool {
	for _, name := range []string{"thead", "th"} {
		e := element{tag: htmlTag{name: name, attrs: map[string]string{}}, enclosing: around}
		if last(applied(rules, e, "display")) == "none" || last(applied(rules, e, "position")) == "absolute" {
			return true
		}
	}
	return false
}

// printsLabel reports whether a ::before rule matching cell prints its data-label.
func printsLabel(rules []cssRule, cell element) bool {
	for _, r := range rules {
		if !strings.Contains(r.decls["content"], "attr(data-label)") {
			continue
		}
		for _, sel := range r.selectors {
			base, ok := strings.CutSuffix(sel, "::before")
			if !ok {
				base, ok = strings.CutSuffix(sel, ":before")
			}
			if ok && cell.matches(base) {
				return true
			}
		}
	}
	return false
}

// oneLine reports whether a white-space value keeps text on one line.
func oneLine(v string) bool { return v == "nowrap" || v == "pre" }

// TestUIAccountsWrapOnAPhone pins AC-2's accounts block at a 390 px phone: each account's row and each pool's line
// may break across lines (a flex row that wraps, a grid, or a block whose white-space wraps), so no row runs past the
// page's right edge the way the owner's screenshot shows the spend and the age cut off.
func TestUIAccountsWrapOnAPhone(t *testing.T) {
	f, body := stateFixture(t)
	css := get(t, f.screen(at(plus(stateNow))), "/ui/static/faro.css", token).Body.String()
	rules := rulesAt(css, phonePx)
	block := byID(t, body, "accounts")
	var rows []string
	for _, class := range []string{"account", "pool"} {
		rows = append(rows, withClass(block, class)...)
	}
	if len(withClass(block, "account")) == 0 {
		t.Fatalf("the accounts block holds no account row:\n%s", block)
	}
	for _, row := range rows {
		e := element{tag: startOf(t, row), enclosing: []string{"live", "health", "accounts"}}
		display := last(applied(rules, e, "display"))
		switch display {
		case "flex", "inline-flex":
			wrap := last(append(applied(rules, e, "flex-wrap"), applied(rules, e, "flex-flow")...))
			if !strings.Contains(wrap, "wrap") || strings.Contains(wrap, "nowrap") {
				t.Errorf("at %d px the row %q is a flex row that does not wrap (flex-wrap %q)", phonePx, visible(row), wrap)
			}
		case "grid", "inline-grid":
		default:
			if v := last(applied(rules, e, "white-space")); oneLine(v) {
				t.Errorf("at %d px the row %q displays %q and keeps white-space %s", phonePx, visible(row), display, v)
			}
		}
	}
}

// TestUIAccountCostStaysOnItsRowOnAPhone pins AC-1(c) of task 74008: at a 390 px phone an account's cost sits inside
// its own row and no rule there gives it a line of its own (a 100% flex basis or width, a grid cell spanning the row),
// so it never reads as belonging to the next account.
func TestUIAccountCostStaysOnItsRowOnAPhone(t *testing.T) {
	f, body := stateFixture(t)
	css := get(t, f.screen(at(plus(stateNow))), "/ui/static/faro.css", token).Body.String()
	rules := rulesAt(css, phonePx)
	all := tokens(body)
	block := byID(t, body, "accounts")
	spends := withClass(block, "acc-spend")
	if len(spends) == 0 {
		t.Fatalf("the accounts block shows no cost:\n%s", block)
	}
	if got := withClass(uiAccountRow(t, body, "codex-fresh"), "acc-spend"); len(got) != 1 {
		t.Errorf("codex-fresh's row holds %d costs, want its own one", len(got))
	}
	rows := accountRows(t, body)
	for _, k := range all {
		if k.closing || !k.hasClass("acc-spend") {
			continue
		}
		spend := outer(body, all, k)
		if !slices.ContainsFunc(rows, func(row string) bool { return strings.Contains(row, spend) }) {
			t.Errorf("cost %q sits outside every account row", visible(spend))
		}
		for _, prop := range []string{"flex", "flex-basis", "width", "grid-column", "grid-area"} {
			for _, v := range styled(rules, all, body, k.start, prop) {
				if strings.Contains(v, "100%") || strings.Contains(v, "span") || strings.Contains(v, "-1") {
					t.Errorf("at %d px the cost %q takes a line of its own: %s: %s", phonePx, visible(spend), prop, v)
				}
			}
		}
	}
}

// last is the value the last rule gives, the one the cascade keeps among rules of one specificity; "" for none.
func last(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// rulesAt is cssRules for a screen width px wide: an @media block counts when every condition it names holds at
// that width (min-width, max-width, a width range; screen or all), never for print or a feature this cannot
// evaluate at a width; other at-rules hold no element rules.
func rulesAt(css string, width float64) []cssRule {
	return cssRules(atWidth(withoutComments(css), width))
}

// withoutComments is css with every comment dropped.
func withoutComments(css string) string {
	for {
		open := strings.Index(css, "/*")
		if open < 0 {
			return css
		}
		end := strings.Index(css[open:], "*/")
		if end < 0 {
			return css[:open]
		}
		css = css[:open] + " " + css[open+end+2:]
	}
}

// atWidth is css with the @media blocks that hold at width unwrapped and every other at-rule dropped.
func atWidth(css string, width float64) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(css, '{')
		if open < 0 {
			return b.String()
		}
		end := closingBrace(css, open)
		prelude, block, whole := strings.TrimSpace(css[:open]), css[open+1:end], css[:min(end+1, len(css))]
		css = css[min(end+1, len(css)):]
		switch {
		case strings.HasPrefix(prelude, "@media"):
			if mediaHolds(strings.ToLower(strings.TrimPrefix(prelude, "@media")), width) {
				b.WriteString(atWidth(block, width))
				b.WriteString("\n")
			}
		case strings.HasPrefix(prelude, "@"):
		default:
			b.WriteString(whole)
			b.WriteString("\n")
		}
	}
}

// mediaHolds reports whether a media query list holds on a screen width px wide.
func mediaHolds(list string, width float64) bool {
	for query := range strings.SplitSeq(list, ",") {
		holds := true
		for part := range strings.SplitSeq(strings.TrimSpace(query), " and ") {
			holds = holds && conditionHolds(strings.TrimSpace(part), width)
		}
		if holds {
			return true
		}
	}
	return false
}

// conditionHolds evaluates one media type or one parenthesised width condition.
func conditionHolds(c string, width float64) bool {
	switch c {
	case "screen", "all", "only screen":
		return true
	}
	inner, ok := strings.CutPrefix(c, "(")
	if !ok {
		return false
	}
	inner = strings.TrimSpace(strings.TrimSuffix(inner, ")"))
	if feature, value, ok := strings.Cut(inner, ":"); ok {
		px, ok := mediaPx(value)
		switch strings.TrimSpace(feature) {
		case "max-width":
			return ok && width <= px
		case "min-width":
			return ok && width >= px
		}
		return false
	}
	f := strings.Fields(inner)
	if len(f) != 3 || f[0] != "width" {
		return false
	}
	px, ok := mediaPx(f[2])
	switch f[1] {
	case "<":
		return ok && width < px
	case "<=":
		return ok && width <= px
	case ">":
		return ok && width > px
	case ">=":
		return ok && width >= px
	}
	return false
}

// mediaPx is a media query length in pixels: em and rem are the browser's 16 px there.
func mediaPx(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	for _, u := range []struct {
		unit string
		px   float64
	}{{"rem", 16}, {"em", 16}, {"px", 1}} {
		if num, ok := strings.CutSuffix(value, u.unit); ok {
			n, err := strconv.ParseFloat(num, 64)
			return n * u.px, err == nil
		}
	}
	return 0, false
}
