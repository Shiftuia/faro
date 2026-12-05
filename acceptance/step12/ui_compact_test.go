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
// whose class carries the status, then the short revision and the agent
// slots, naming "paused" only while the scheduler is paused and the broker
// only while it is not reachable, compatible and ok. Open alerts follow as
// kind and subject, with no separator dangling after the last.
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
	shows(t, line, "aaaaaaaa", "slots", "5")
	hides(t, line, "paused", "unreachable", "incompatible")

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

// TestUIAsOfIsNeverInTheFuture pins AC-9's "as of": a health check at the
// queue's instant, a few seconds before it, or any time after it reads
// "just now", never a future "in Ns". The screen reads health after the
// queue, so a later check is the gap between the two reads (a slow or busy
// health read), however long, never news from the future.
func TestUIAsOfIsNeverInTheFuture(t *testing.T) {
	f := setup(t)
	for _, skew := range []time.Duration{0, 400 * time.Millisecond, 2 * time.Second, -2 * time.Second, 6 * time.Second, 90 * time.Second, time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			h := ui.New(injected{next: f.reads(at(epoch)), target: readOf("/v1/health", false), answer: checkedAt(t, plus(skew))})
			text := visible(byID(t, page(t, h, "/ui/", http.StatusOK), "health"))
			label := strings.Index(text, "as of")
			if label < 0 {
				t.Fatalf("the header shows no \"as of\":\n%s", text)
			}
			if after := strings.TrimLeft(text[label+len("as of"):], ": "); !strings.HasPrefix(after, "just now") {
				t.Errorf("as of reads %q, want \"just now\"", after)
			}
			hides(t, text, "in 0s", "in 1s", "in 2s", "in 6s", "in 1m", "in 1h")
		})
	}
}

// usagePill is the header's usage pill of account.
func usagePill(t *testing.T, header, account string) string {
	t.Helper()
	for _, p := range withClass(header, "usage") {
		if strings.Contains(visible(p), account) {
			return p
		}
	}
	t.Fatalf("no usage pill names %s in\n%s", account, header)
	return ""
}

// TestUIMoneyIsDollarsWithCents pins how the screen and the task page show
// the read API's cost_usd: a dollar sign and two decimals, a known zero as
// $0.00, never a bare number; an account whose 24 h invocations reported no
// cost reads "—" in its pill and in the spend count, never $0.00.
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
		header := byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "health")
		shows(t, visible(usagePill(t, header, "primary-account")), "$1.25")
		unspent := visible(usagePill(t, header, "idle"))
		shows(t, unspent, "$0.00")
		hides(t, unspent, "—")
	})
	t.Run("unreported account costs", func(t *testing.T) {
		f := setup(t)
		f.finished(t, 12, "execute", "succeeded", "", 5, epoch, costs(nil, nil)...)
		body := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
		for _, text := range []string{visible(usagePill(t, byID(t, body, "health"), "primary-account")), visible(byID(t, body, "count-spend"))} {
			shows(t, text, "—")
			hides(t, text, "$0.00")
		}
	})
	t.Run("task page", func(t *testing.T) {
		f := setup(t)
		task, _ := f.costTask(t, 10, []int{40, 20}, costs("0.1"), costs("0.2"))
		body := page(t, f.screen(at(epoch)), "/ui/tasks/"+string(task), http.StatusOK)
		shows(t, byID(t, body, "timeline"), "$0.10", "$0.20")
		shows(t, byID(t, body, "totals"), "$0.30")
	})
}
