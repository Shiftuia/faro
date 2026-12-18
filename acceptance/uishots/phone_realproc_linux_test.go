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
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// The owner's phone (task 69097): an iPhone viewport of 390 x 844 CSS pixels.
const phoneWidth, phoneHeight = 390, 844

// phoneClock is the read clock of the measured pages: three hours after the seed's first minute, so the seeded
// runs fall in the last 24 h (an account shows its spend) and the windows' resets are still ahead.
var phoneClock = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// box is an element's border box in its page's CSS pixels.
type box struct{ Left, Right, Top, Bottom float64 }

// accountBoxes are one account row's parts on the phone; a part the row does not show is nil.
type accountBoxes struct {
	Text                      string
	Name, State, Reset, Spend *box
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
    d.querySelectorAll("#accounts .account").forEach(function (row) {
      var others = [];
      for (var i = 0; i < row.children.length; i++) {
        var c = row.children[i];
        if (shown(c) && !c.classList.contains("acc-spend")) others.push(box(c));
      }
      r.Accounts.push({Text: row.textContent.replace(/\s+/g, " ").trim(), Name: part(row, ".acc-name"), State: part(row, ".state"),
        Reset: part(row, ".acc-reset"), Spend: part(row, ".acc-spend"), Others: others});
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
// account row the state shares the name's line, the reset sits on a line below the name and the spend has a line
// of its own.
func TestUIFitsA390x844PhoneWithoutSidewaysScroll(t *testing.T) {
	fx, _ := seeded(t)
	cfg, db := load(t, fx)
	reads := api.NewReadHandlerWith(db, cfg, api.ReadDeps{Now: func() time.Time { return phoneClock }, Host: phoneHost})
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

// accountLines checks the account rows' lines; the seeded accounts show a reset and a spend, so both are checked.
func accountLines(t *testing.T, rows []accountBoxes) {
	t.Helper()
	if len(rows) == 0 {
		t.Fatal("the screen shows no account row")
	}
	resets, spends := 0, 0
	for _, a := range rows {
		if a.Name == nil {
			t.Errorf("account row %q shows no name", a.Text)
			continue
		}
		if a.State != nil && !sameLine(*a.Name, *a.State) {
			t.Errorf("account row %q: the state %+v is not on the name's line %+v", a.Text, *a.State, *a.Name)
		}
		if a.Reset != nil {
			resets++
			if a.Reset.Top < a.Name.Bottom-1 {
				t.Errorf("account row %q: the reset %+v is not below the name %+v", a.Text, *a.Reset, *a.Name)
			}
		}
		if a.Spend != nil {
			spends++
			for _, o := range a.Others {
				if overlap(*a.Spend, o) > 1 {
					t.Errorf("account row %q: the spend %+v shares its line with %+v", a.Text, *a.Spend, o)
					break
				}
			}
		}
	}
	if resets == 0 || spends == 0 {
		t.Errorf("no seeded account row shows a reset (%d) or a spend (%d) to check", resets, spends)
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

// phoneHost is the daemon's own health facts, so the screen's header and its accounts block render.
func phoneHost(context.Context) (api.HostFacts, error) {
	health, version := contract.HealthBrokerHealthOk, "2.1.322"
	live := contract.SHA256(strings.Repeat("a", 64))
	since := contract.Timestamp(phoneClock.Format("2006-01-02T15:04:05.000000000Z"))
	return api.HostFacts{
		Revision: contract.GitSHA(strings.Repeat("a", 40)),
		Broker:   contract.HealthBroker{Reachable: true, Compatible: true, Health: &health, Since: since},
		Runners:  []contract.HealthRunnersElem{{CLI: "subscription", Version: &version, FixtureTested: true}},
		Disk:     contract.HealthDisk{RunRootFreeMiB: 1234},
		Config: contract.HealthConfig{
			LiveSHA256: live,
			LastRead: contract.HealthConfigLastRead{
				SHA256: &live, At: since, Outcome: contract.HealthConfigLastReadOutcomeStarted, RestartFields: []string{},
			},
		},
	}, nil
}
