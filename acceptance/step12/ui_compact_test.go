package step12_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ui"
)

// TestUIHealthIsOneHeaderLine pins the compact screen's header: health is one
// line, not a table of rows, led by a status dot whose class carries the
// status, then the short revision, the broker, the engine lag and the agent
// slots, naming "paused" only while the scheduler is paused. Open alerts
// follow it as kind and subject, with no separator dangling after the last.
func TestUIHealthIsOneHeaderLine(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots = 5
	status := read(t, f.reads(at(epoch)), "/v1/health", schemaHealth)["status"].(string)
	want(t, status, "green")

	header := section(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")
	hides(t, header, "<table", "<tr", "<br", "<li", "<dl")
	shows(t, header, `class="dot dot-green"`)
	line := visible(header)
	shows(t, line, "aaaaaaaa", "reachable", "lag", "7ms", "slots", "5")
	hides(t, line, "paused")

	operatorSwitch(t, f.db, 50, "pause", 1, epoch, nil)
	paused := section(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")
	hides(t, paused, "<table", "<tr")
	shows(t, visible(paused), "paused")

	must(t, f.engine(at(epoch)).RaiseAlert(t.Context(), contract.AlertKindEngineLag, "writer behind"))
	alerted := section(t, page(t, f.screen(at(epoch)), "/ui/", http.StatusOK), "health")
	hides(t, alerted, "<table", "<tr", "<li", "dot-green")
	shows(t, alerted, `class="dot dot-yellow"`)
	text := visible(alerted)
	shows(t, text, "engine_lag", "writer behind")
	if strings.HasSuffix(text, "·") || strings.HasSuffix(text, "&middot;") {
		t.Errorf("the alerts end with a dangling separator: %q", text)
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

// TestUIAsOfIsNeverInTheFuture pins the page's own "as of": a health check
// at the queue's instant, a few seconds before it, or any time after it reads
// "just now", never a future "in Ns". The screen reads health after the
// queue, so a later check is the gap between the two reads (a slow or busy
// health read), however long, never news from the future.
func TestUIAsOfIsNeverInTheFuture(t *testing.T) {
	f := setup(t)
	for _, skew := range []time.Duration{0, 400 * time.Millisecond, 2 * time.Second, -2 * time.Second, 6 * time.Second, 90 * time.Second, time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			h := ui.New(injected{next: f.reads(at(epoch)), target: readOf("/v1/health", false), answer: checkedAt(t, plus(skew))})
			text := visible(page(t, h, "/ui/", http.StatusOK))
			label := strings.Index(text, "as of")
			if label < 0 {
				t.Fatalf("the page shows no \"as of\":\n%s", text)
			}
			if after := strings.TrimLeft(text[label+len("as of"):], ": "); !strings.HasPrefix(after, "just now") {
				t.Errorf("as of reads %q, want \"just now\"", after)
			}
			hides(t, text, "in 0s", "in 1s", "in 2s", "in 6s", "in 1m", "in 1h")
		})
	}
}

// TestUIMoneyIsDollarsWithCents pins how the screen and the task page show
// the read API's cost_usd: a dollar sign and two decimals, a zero sum of a
// known account as $0.00, never a bare number.
func TestUIMoneyIsDollarsWithCents(t *testing.T) {
	t.Run("running cost", func(t *testing.T) {
		body := page(t, queueFixture(t).screen(at(epoch)), "/ui/", http.StatusOK)
		shows(t, visible(rowWith(t, section(t, body, "running"), taskLink(14))), "$0.75")
	})
	t.Run("account costs", func(t *testing.T) {
		f := setup(t)
		idle := f.cfg.Routing.Accounts[0]
		idle.ID = "idle"
		f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, idle)
		f.finished(t, 12, "execute", "succeeded", "", 5, epoch, costs("0.25", "1")...)
		block := section(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "accounts")
		want(t, strings.Count(rowOf(t, block, "primary-account"), "$1.25"), 2)
		unspent := rowOf(t, block, "idle")
		want(t, strings.Count(unspent, "$0.00"), 2)
		hides(t, unspent, ">0<")
	})
	t.Run("task page", func(t *testing.T) {
		f := setup(t)
		task, _ := f.costTask(t, 10, []int{40, 20}, costs("0.1"), costs("0.2"))
		body := page(t, f.screen(at(epoch)), "/ui/tasks/"+string(task), http.StatusOK)
		shows(t, section(t, body, "timeline"), "$0.10", "$0.20")
		shows(t, section(t, body, "totals"), "$0.30")
	})
}
