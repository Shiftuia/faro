package step12_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/notify"
)

// Record only alerts. Exhausting the ladder can also send a gate notification.
type alertSink []string

func (s *alertSink) Send(_ context.Context, m notify.Message) (string, error) {
	if m.Kind == contract.NotificationTemplateAlert {
		*s = append(*s, m.Title+"\n"+m.Body)
	}
	return string(m.ID), nil
}

func refusedRoute(detail any) object {
	return object{"class": "route_incompatible", "detail": detail, "http_status": nil, "error_code": nil, "resets_at": nil}
}

func openRouteAlerts(t *testing.T, f *fixture) string {
	t.Helper()
	return strings.Join(rowsOf(t, f.peer, `SELECT subject FROM alerts WHERE kind='route_incompatible'
		AND cleared_event_id IS NULL ORDER BY subject`), ",")
}

// Both accounts have a job before either ends. Their refusals must preserve the first
// diagnosis, even when the second has different text and comes from a different task.
func TestRouteIncompatibleAlertsOnceAcrossAccountsUntilSuccess(t *testing.T) {
	const subject = "agy/gemini-4-neon-high"
	const detail = "account agy-a, effort none: invalid model selection"
	r := newTimelineRunnerRig(t, []contract.Account{
		timelineAccount("agy-a", contract.CLIAgy), timelineAccount("agy-b", contract.CLIAgy),
	}, []contract.Candidate{{CLI: contract.CLIAgy, Model: "gemini-4-neon-high", Effort: contract.EffortNone}})
	f := r.f
	f.cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "http://127.0.0.1:9/hooks/faro", SecretFile: "/run/faro/webhook.secret"}
	f.cfg.Notify.PerKindMinIntervalS = 0
	now := func() time.Time { return r.now }
	r.e = f.brokerEngine(now, brokertest.NewFake("held"))
	var agent, chat alertSink
	sender := dispatch.NewNotifications(f.db, r.e, dispatch.Sinks{Agent: &agent, Chat: &chat}, f.cfg, now)
	w := f.writes(r.e)
	first, a := routeOf(t, f, r.e, submit(t, w, "first-refusal"))
	second, b := routeOf(t, f, r.e, submit(t, w, "second-refusal"))
	want(t, a, "agy/agy-a")
	want(t, b, "agy/agy-b")

	for _, tc := range []struct {
		name       string
		job        job
		at, reason string
	}{
		{"first", first, minute, "invalid\nmodel\x1bselection"},
		{"duplicate", second, plus(2 * time.Minute), "another reason"},
	} {
		r.endRun(t, tc.job, tc.at, "failed", nil, refusedRoute(tc.reason), nil)
		t.Run(tc.name, func(t *testing.T) {
			doc := read(t, f.reads(now), "/v1/health", schemaHealth)
			alerts := list(t, doc["open_alerts"])
			want(t, len(alerts), 1)
			want(t, doc["status"], any("yellow"))
			alert := alerts[0].(object)
			want(t, alert["kind"], any("route_incompatible"))
			want(t, alert["subject"], any(subject))
			want(t, alert["severity"], any("alert"))
			want(t, alert["detail"], any(detail))
			shows(t, visible(page(t, f.screen(now), "/ui/", http.StatusOK)), "route_incompatible", subject, detail)
		})
		must(t, sender.Once(t.Context()))
		if len(agent) != 1 {
			t.Errorf("%s refusal: got %d agent alerts, want one", tc.name, len(agent))
		}
	}
	want(t, total(t, f, "switches"), 0)
	third, _ := routeOf(t, f, r.e, submit(t, w, "healthy-again"))
	r.endRun(t, third, plus(3*time.Minute), "succeeded", nil, nil, nil)
	must(t, sender.Once(t.Context()))
	want(t, openRouteAlerts(t, f), "")
	want(t, len(chat), 0)
	want(t, len(agent), 2)
	shows(t, agent[0], "route_incompatible", subject, detail)
	shows(t, agent[1], "cleared", subject)
	hides(t, agent[1], detail, "another reason")
}

func TestReloadClearsOnlyRetiredRouteAlerts(t *testing.T) {
	const first = "gemini-3.1-pro-high"
	const second = "gemini-4-neon-high"
	candidates := []contract.Candidate{
		{CLI: contract.CLIAgy, Model: first, Effort: contract.EffortNone},
		{CLI: contract.CLIAgy, Model: second, Effort: contract.EffortNone},
		{CLI: contract.CLIOpencode, Model: first, Effort: contract.EffortHigh},
	}
	r := newTimelineRunnerRig(t, []contract.Account{
		timelineAccount("agy-a", contract.CLIAgy), timelineAccount("open-a", contract.CLIOpencode),
	}, candidates)
	f := r.f
	task := submit(t, f.writes(r.e), "three-refusals")
	r.endRun(t, admitted(t, f, r.e, task), minute, "failed", nil, refusedRoute(nil), nil)
	for _, n := range []int{2, 3} {
		next, _, _, _ := attempt(t, f, task, n)
		cmd, session, _ := admittedJob(t, f, next)
		r.endRun(t, job{task, next, cmd, session}, plus(time.Duration(n)*time.Minute), "failed", nil, refusedRoute("unavailable"), nil)
	}
	if got := openRouteAlerts(t, f); got != "agy/"+first+",agy/"+second+",opencode/"+first {
		t.Errorf("want an open alert for each refused CLI and model, got %q", got)
	}
	h := f.reads(at(plus(3 * time.Minute)))
	details := map[string]any{}
	for _, entry := range list(t, read(t, h, "/v1/health", schemaHealth)["open_alerts"]) {
		alert := entry.(object)
		details[alert["subject"].(string)] = alert["detail"]
	}
	if details["opencode/"+first] != "account open-a, effort high: unavailable" {
		t.Errorf("missing or wrong OpenCode detail: %v", details)
	}

	cfg := f.cfg
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*", Candidates: candidates[:1],
	}}
	_, err := r.e.Reload(t.Context(), cfg, pricing.Catalog{}, mcp.Registry{}, commitSHA(), reloadBodies(t))
	must(t, err)
	want(t, openRouteAlerts(t, f), "agy/"+first)
	alerts := list(t, read(t, h, "/v1/health", schemaHealth)["open_alerts"])
	want(t, len(alerts), 1)
	alert := alerts[0].(object)
	want(t, alert["detail"], any("account agy-a, effort none"))
	want(t, total(t, f, "switches"), 0)
}
