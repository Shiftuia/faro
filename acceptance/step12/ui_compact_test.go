package step12_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// TestUIHealthIsOneHeaderLine pins AC-9: the header leads with a status dot
// whose class carries the status, then the agent slots in words ("N of M
// agent slots busy", task 74008; "M agent slots" while the queue read
// fails) and the short revision with its "as of" in one muted element
// (class `meta`), naming "paused" only while the scheduler is paused and
// the broker only while it is not reachable, compatible and ok. Open alerts
// follow as kind and subject, with no separator dangling after the last.
func TestUIHealthIsOneHeaderLine(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots = 5
	status := read(t, f.reads(at(epoch)), "/v1/health", schemaHealth)["status"].(string)
	want(t, status, "green")
	dot := func(header string) []string {
		var out []string
		for _, d := range withClass(header, "dot") {
			out = append(out, startOf(t, d).classes()...)
		}
		return out
	}

	header := byID(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")
	want(t, startOf(t, header).name, "header")
	hides(t, header, "<table", "<tr")
	shows(t, strings.Join(dot(header), " "), "dot-green")
	line := visible(header)
	shows(t, line, "0 of 5 agent slots busy")
	hides(t, line, "paused", "unreachable", "incompatible")
	meta := withClass(header, "meta")
	if len(meta) != 1 {
		t.Fatalf("the header holds %d muted meta elements, want one holding the revision and as of:\n%s", len(meta), header)
	}
	shows(t, visible(meta[0]), "aaaaaaaa", "as of")
	hides(t, visible(meta[0]), "slots")
	blind := ui.New(injected{next: f.reads(at(epoch)), target: readOf("/v1/queue", false), answer: refused})
	unread := visible(byID(t, page(t, blind, "/ui/", http.StatusOK), "health"))
	shows(t, unread, "5 agent slots")
	hides(t, unread, "busy")

	operatorSwitch(t, f.db, 50, "pause", 1, epoch, nil)
	shows(t, visible(byID(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")), "paused")

	unreachable := func(d *api.ReadDeps) {
		d.Host = func(ctx context.Context) (api.HostFacts, error) {
			facts, err := hostFacts(ctx)
			facts.Broker.Reachable = false
			return facts, err
		}
	}
	shows(t, visible(byID(t, page(t, f.screen(at(epoch), unreachable), "/ui/", http.StatusOK), "health")), "unreachable")

	must(t, f.engine(at(epoch)).RaiseAlert(t.Context(), contract.AlertKindEngineLag, "writer behind"))
	alerted := byID(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")
	classes := strings.Join(dot(alerted), " ")
	shows(t, classes, "dot-yellow")
	hides(t, classes, "dot-green")
	text := visible(alerted)
	shows(t, text, "engine_lag", "writer behind")
	if strings.HasSuffix(text, "·") || strings.Contains(text, "· ·") {
		t.Errorf("the header holds a dangling separator: %q", text)
	}
}

// checkedAt rewrites the real health answer so it was checked at ts, the
// skew between the health and the queue reads of one live render.
func checkedAt(t *testing.T, ts string) func(http.ResponseWriter, *http.Request, *httptest.ResponseRecorder) {
	return func(w http.ResponseWriter, _ *http.Request, served *httptest.ResponseRecorder) {
		body := served.Body.String()
		from := `"checked_at":"` + epoch + `"`
		if !strings.Contains(body, from) {
			t.Errorf("health answer holds no %s:\n%s", from, body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.ReplaceAll(body, from, `"checked_at":"`+ts+`"`)))
	}
}

// TestUIAsOfIsTheHealthChecksClockTime pins the header's "as of" (task
// 74008): the clock time of the health check, never a relative "just now"
// that reads the same on a page that stopped refreshing. It is a <time>
// whose datetime is checked_at, marked data-local for the browser to show
// in its own zone, with the server's text naming its local hour and minute,
// whatever the skew between the health and the queue reads.
func TestUIAsOfIsTheHealthChecksClockTime(t *testing.T) {
	f := setup(t)
	for _, skew := range []time.Duration{0, 2 * time.Second, -2 * time.Second, 90 * time.Second, time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			h := ui.New(injected{next: f.reads(at(epoch)), target: readOf("/v1/health", false), answer: checkedAt(t, plus(skew))})
			header := byID(t, page(t, h, "/ui/", http.StatusOK), "health")
			text := visible(header)
			if !strings.Contains(text, "as of") {
				t.Fatalf("the header shows no \"as of\":\n%s", text)
			}
			hides(t, text, "just now", "ago")
			var meta string
			if m := withClass(header, "meta"); len(m) == 1 {
				meta = m[0]
			}
			localTime(t, meta, plus(skew))
		})
	}
}

// TestUIMoneyIsDollarsWithCents pins how the screen and the task page show
// the read API's cost_usd: a dollar sign and two decimals, a known zero as
// $0.00, never a bare number. An account's row shows its known spend; one
// whose 24 h invocations reported no cost shows none there, neither "—" nor
// $0.00 (task 15832), while the spend count reads "—"; nor does one whose
// known 24 h cost is zero (task 74008).
func TestUIMoneyIsDollarsWithCents(t *testing.T) {
	t.Run("running cost", func(t *testing.T) {
		body := page(t, queueFixture(t).screen(at(epoch)), "/ui/", http.StatusOK)
		shows(t, visible(laneWith(t, byID(t, body, "now"), taskLink(14))), "$0.75")
	})
	t.Run("account costs", func(t *testing.T) {
		f := setup(t)
		idle := f.cfg.Routing.Accounts[0]
		idle.ID = "idle"
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, idle)
		f.finished(t, 12, "execute", "succeeded", "", 5, epoch, costs("0.25", "1")...)
		body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
		shows(t, visible(uiAccountRow(t, body, "primary-account")), "$1.25")
		hides(t, visible(uiAccountRow(t, body, "idle")), "$", "—")
	})
	t.Run("unreported account costs", func(t *testing.T) {
		f := setup(t)
		f.finished(t, 12, "execute", "succeeded", "", 5, epoch, costs(nil, nil)...)
		body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
		hides(t, visible(uiAccountRow(t, body, "primary-account")), "—", "$0.00")
		spend := visible(byID(t, body, "count-spend"))
		shows(t, spend, "—")
		hides(t, spend, "$0.00")
	})
	t.Run("task page", func(t *testing.T) {
		f := setup(t)
		task, _ := f.costTask(t, 10, []int{40, 20}, costs("0.1"), costs("0.2"))
		body := page(t, f.screen(at(epoch)), "/ui/tasks/"+string(task), http.StatusOK)
		shows(t, byID(t, body, "history"), "$0.10", "$0.20")
		shows(t, byID(t, body, "task"), "$0.30")
	})
}
