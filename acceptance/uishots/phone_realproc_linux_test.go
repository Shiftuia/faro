//go:build realproc && linux

package uishots_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/ui"
)

// The owner's phone (task 69097): an iPhone viewport of 390 x 844 CSS pixels.
const phoneWidth, phoneHeight = 390, 844

// box is an element's border box in its page's CSS pixels.
type box struct{ Left, Right, Top, Bottom float64 }

// accountBoxes are one account row's or pool sub-row's parts on the phone; a part the row does not show is nil.
type accountBoxes struct {
	Text               string
	Name, State, Spend *box
	// Windows are the boxes of the row's shown limit windows (class win), in order; Bars those of its shown bars.
	Windows, Bars []box
	// Others are the boxes of the row's shown children but its spend.
	Others []box
}

// phonePage is what the harness measured on one page in a 390 px frame.
type phonePage struct {
	Name                     string
	ClientWidth, ScrollWidth float64
	// Overflow names every table cell or accounts element whose box reaches past the frame's edges.
	Overflow []string
	// Squeezed names every shown table cell narrower than 60% of the frame: a column, not a card's row.
	Squeezed []string
	Accounts []accountBoxes
}

// phoneHarness frames each page at 390 x 844 on the pages' own origin and, once all have loaded, writes what it
// measured as base64 JSON into #out, which the browser's --dump-dom prints.
const phoneHarness = `<!doctype html>
<html><head><meta charset="utf-8"><title>phone</title></head>
<body style="margin:0"><pre id="out"></pre><script>
(function () {
  var pages = PAGES, results = [], left = pages.length;
  function shown(e) { var b = e.getBoundingClientRect(); return b.width > 0 || b.height > 0; }
  function box(e) { var b = e.getBoundingClientRect(); return {Left: b.left, Right: b.right, Top: b.top, Bottom: b.bottom}; }
  function what(e) {
    var holder = e.closest("[id]");
    return (holder ? "#" + holder.id + " " : "") + e.tagName.toLowerCase() + (e.className ? "." + e.className : "") +
      (e.getAttribute("data-label") ? " [" + e.getAttribute("data-label") + "]" : "") + " " + JSON.stringify(e.textContent.trim().slice(0, 40));
  }
  function part(row, sel) { var e = row.querySelector(sel); return e && shown(e) ? box(e) : null; }
  function measure(p, frame) {
    var d = frame.contentDocument, root = d.documentElement, vw = root.clientWidth;
    var r = {Name: p.name, ClientWidth: vw, ScrollWidth: root.scrollWidth, Overflow: [], Squeezed: [], Accounts: []};
    function edges(e) {
      if (!shown(e)) return;
      var b = e.getBoundingClientRect();
      if (b.right > vw + 0.5 || b.left < -0.5) r.Overflow.push(what(e) + " spans " + Math.round(b.left) + ".." + Math.round(b.right));
    }
    d.querySelectorAll("td").forEach(function (td) {
      if (!shown(td)) return;
      edges(td);
      var w = td.getBoundingClientRect().width;
      if (w < 0.6 * vw) r.Squeezed.push(what(td) + " " + Math.round(w) + " px wide");
    });
    d.querySelectorAll("#accounts *").forEach(edges);
    d.querySelectorAll("#accounts .account, #accounts .pool").forEach(function (row) {
      if (!shown(row)) return;
      var others = [], windows = [], bars = [];
      row.querySelectorAll(".win").forEach(function (w) { if (shown(w)) windows.push(box(w)); });
      row.querySelectorAll("meter, progress").forEach(function (b) { if (shown(b)) bars.push(box(b)); });
      for (var i = 0; i < row.children.length; i++) {
        var c = row.children[i];
        if (shown(c) && !c.classList.contains("acc-spend")) others.push(box(c));
      }
      r.Accounts.push({Text: row.textContent.replace(/\s+/g, " ").trim(), Name: part(row, ".acc-name"), State: part(row, ".state"),
        Spend: part(row, ".acc-spend"), Windows: windows, Bars: bars, Others: others});
    });
    return r;
  }
  pages.forEach(function (p) {
    var frame = document.createElement("iframe");
    frame.width = String(WIDTH); frame.height = String(HEIGHT);
    frame.style.border = "0"; frame.style.display = "block";
    frame.onload = function () {
      results.push(measure(p, frame));
      if (--left === 0) document.getElementById("out").textContent = btoa(unescape(encodeURIComponent(JSON.stringify(results))));
    };
    frame.src = p.path;
    document.body.appendChild(frame);
  });
})();
</script></body></html>`

// TestUIFitsA390x844PhoneWithoutSidewaysScroll pins AC-2 and AC-3 in a real browser (the Go toolchain image's
// headless chromium): the screen, the running task's page, the work types and the page of an unknown path, framed
// at 390 x 844 over the seeded state, each have a scroll width no larger than the frame, so the page never scrolls
// sideways; no table cell and no part of the accounts block reaches past the frame's edge; every table cell is at
// least 60% of the frame wide, a card's row, never a squeezed column that prints one letter per line; and on every
// shown account row and pool sub-row the state shares the name's line, each limit window sits on a line of its own
// below the name (task 77171) and the spend sits on the name's line to its right, overlapping no other part of the
// row (task 74008: the cost stays on its own account's row, never a line that reads as the next account's).
func TestUIFitsA390x844PhoneWithoutSidewaysScroll(t *testing.T) {
	fx, _ := seeded(t)
	cfg, db := load(t, fx)
	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock }, Host: screenHost})
	pages := []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}{
		{"screen", "/ui/"},
		{"task", "/ui/tasks/" + string(fx.Running)},
		{"work-types", "/ui/work-types"},
		{"not-found", "/ui/no-such-page"},
	}
	list, err := json.Marshal(pages)
	must(t, err)
	harness := strings.NewReplacer("PAGES", string(list), "WIDTH", fmt.Sprint(phoneWidth), "HEIGHT", fmt.Sprint(phoneHeight)).
		Replace(phoneHarness)
	mux := http.NewServeMux()
	mux.Handle("/ui/", owned(ui.New(reads)))
	mux.HandleFunc("/harness", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, harness)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	measured := measurePhone(t, srv.URL+"/harness")
	if len(measured) != len(pages) {
		t.Fatalf("the harness measured %d pages, want %d", len(measured), len(pages))
	}
	for _, p := range measured {
		if p.ClientWidth < phoneWidth-20 || p.ClientWidth > phoneWidth {
			t.Errorf("%s: the frame's viewport is %.0f px wide, want about %d", p.Name, p.ClientWidth, phoneWidth)
		}
		if p.ScrollWidth > p.ClientWidth {
			t.Errorf("%s scrolls sideways on a %d px phone: scroll width %.0f px over a %.0f px viewport", p.Name, phoneWidth, p.ScrollWidth, p.ClientWidth)
		}
		if len(p.Overflow) > 0 {
			t.Errorf("%s: %d elements reach past the %.0f px viewport, first %q", p.Name, len(p.Overflow), p.ClientWidth, p.Overflow[:min(5, len(p.Overflow))])
		}
		if len(p.Squeezed) > 0 {
			t.Errorf("%s: %d table cells are squeezed columns, not a card's rows, first %q", p.Name, len(p.Squeezed), p.Squeezed[:min(5, len(p.Squeezed))])
		}
		if p.Name == "screen" {
			accountLines(t, p.Accounts)
		}
	}
}

// TestUIAccountsFitA1280DesktopInAlignedColumns pins task 77171's AC-1 in a real browser: the screen framed at
// 1280 x 800 never scrolls sideways and no part of the accounts block reaches past the frame; every account row
// starts its status at one x, and every row's and pool sub-row's last window ends at one x, the right edge of the
// last column. Task 78203's AC-1: every window of every row, not only its last, sits in that one right-hand column
// (each starts at one x and ends at one x, and so does each bar), each on a line of its own below the one before it,
// so the first of an account's three windows never lands in a middle column; the seed holds such an account.
func TestUIAccountsFitA1280DesktopInAlignedColumns(t *testing.T) {
	fx, _ := seeded(t)
	cfg, db := load(t, fx)
	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return screenClock }, Host: screenHost})
	harness := strings.NewReplacer("PAGES", `[{"name":"screen","path":"/ui/"}]`, "WIDTH", "1280", "HEIGHT", "800").
		Replace(phoneHarness)
	mux := http.NewServeMux()
	mux.Handle("/ui/", owned(ui.New(reads)))
	mux.HandleFunc("/harness", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, harness)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	measured := measurePhone(t, srv.URL+"/harness")
	if len(measured) != 1 {
		t.Fatalf("the harness measured %d pages, want 1", len(measured))
	}
	p := measured[0]
	if p.ScrollWidth > p.ClientWidth {
		t.Errorf("the screen scrolls sideways at 1280 px: scroll width %.0f px over a %.0f px viewport", p.ScrollWidth, p.ClientWidth)
	}
	if len(p.Overflow) > 0 {
		t.Errorf("%d accounts elements reach past the 1280 px viewport, first %q", len(p.Overflow), p.Overflow[:min(5, len(p.Overflow))])
	}
	var stateLeft, windowsRight, winLeft, winRight, barLeft, barRight []float64
	most := 0
	for _, a := range p.Accounts {
		if a.State != nil {
			stateLeft = append(stateLeft, a.State.Left)
		}
		if n := len(a.Windows); n > 0 {
			windowsRight = append(windowsRight, a.Windows[n-1].Right)
		}
		most = max(most, len(a.Windows))
		for i, w := range a.Windows {
			winLeft, winRight = append(winLeft, w.Left), append(winRight, w.Right)
			if i > 0 && w.Top < a.Windows[i-1].Bottom-1 {
				t.Errorf("at 1280 px account row %q: the window %+v shares a line with the one before it %+v", a.Text, w, a.Windows[i-1])
			}
		}
		for _, b := range a.Bars {
			barLeft, barRight = append(barLeft, b.Left), append(barRight, b.Right)
		}
	}
	if len(stateLeft) == 0 || len(windowsRight) == 0 {
		t.Fatalf("no account row shows a status (%d) or a window (%d) to align", len(stateLeft), len(windowsRight))
	}
	if most < 3 {
		t.Errorf("no seeded row shows three windows (at most %d) to check that every one sits in the windows column", most)
	}
	for _, edge := range []struct {
		what string
		xs   []float64
	}{
		{"status starts", stateLeft}, {"last windows end", windowsRight}, {"windows start", winLeft},
		{"windows end", winRight}, {"bars start", barLeft}, {"bars end", barRight},
	} {
		if lo, hi := slices.Min(edge.xs), slices.Max(edge.xs); hi-lo > 1 {
			t.Errorf("the rows' %s at x from %.0f to %.0f px, want one column", edge.what, lo, hi)
		}
	}
}

// accountLines checks the account rows' lines; the seeded accounts show windows and a spend, so both are checked.
func accountLines(t *testing.T, rows []accountBoxes) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatal("the screen shows no account row")
	}
	windows, spends := 0, 0
	for _, a := range rows {
		if a.Name == nil {
			t.Errorf("account row %q shows no name", a.Text)
			continue
		}
		if a.State != nil && !sameLine(*a.Name, *a.State) {
			t.Errorf("account row %q: the state %+v is not on the name's line %+v", a.Text, *a.State, *a.Name)
		}
		for i, w := range a.Windows {
			windows++
			if w.Top < a.Name.Bottom-1 {
				t.Errorf("account row %q: the window %+v is not below the name %+v", a.Text, w, *a.Name)
			}
			if i > 0 && w.Top < a.Windows[i-1].Bottom-1 {
				t.Errorf("account row %q: the window %+v shares a line with the one before it %+v", a.Text, w, a.Windows[i-1])
			}
		}
		if a.Spend != nil {
			spends++
			if !sameLine(*a.Name, *a.Spend) || a.Spend.Left < a.Name.Right {
				t.Errorf("account row %q: the spend %+v is not on the name's line %+v, right of it", a.Text, *a.Spend, *a.Name)
			}
			for _, o := range a.Others {
				if overlap(*a.Spend, o) > 1 && min(a.Spend.Right, o.Right)-max(a.Spend.Left, o.Left) > 1 {
					t.Errorf("account row %q: the spend %+v overlaps %+v", a.Text, *a.Spend, o)
					break
				}
			}
		}
	}
	if windows == 0 || spends == 0 {
		t.Errorf("no seeded account row shows a window (%d) or a spend (%d) to check", windows, spends)
	}
}

// overlap is how far two boxes share vertical extent.
func overlap(a, b box) float64 { return min(a.Bottom, b.Bottom) - max(a.Top, b.Top) }

// sameLine reports whether two boxes share more than half the shorter one's height.
func sameLine(a, b box) bool {
	return overlap(a, b) > 0.5*min(a.Bottom-a.Top, b.Bottom-b.Top)
}

// measurePhone loads the harness in headless chromium (chromium by name, or CHROMIUM), its profile in a scratch
// dir of its own, and decodes what it wrote into #out.
func measurePhone(t *testing.T, url string) []phonePage {
	t.Helper()
	browser := os.Getenv("CHROMIUM")
	if browser == "" {
		browser = "chromium"
	}
	scratch, err := os.MkdirTemp("", "faro-phone-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(scratch) })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser,
		"--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--hide-scrollbars",
		"--no-first-run", "--disable-extensions", "--disable-background-networking", "--disable-sync",
		"--disable-crash-reporter", "--no-proxy-server", "--force-device-scale-factor=1",
		"--user-data-dir="+filepath.Join(scratch, "profile"), "--window-size=1280,1000",
		"--virtual-time-budget=10000", "--dump-dom", url)
	cmd.Env = append(os.Environ(), "HOME="+scratch, "TMPDIR="+scratch)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil {
		t.Fatalf("%s --dump-dom: %v\n%s", browser, err, stderr.String())
	}
	dom := stdout.String()
	_, rest, ok := strings.Cut(dom, `<pre id="out">`)
	encoded, _, closed := strings.Cut(rest, "</pre>")
	if !ok || !closed || strings.TrimSpace(encoded) == "" {
		t.Fatalf("the harness wrote no measurement (a frame never loaded?):\n%s\n%s", dom, stderr.String())
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	must(t, err)
	var pages []phonePage
	must(t, json.Unmarshal(raw, &pages))
	return pages
}
