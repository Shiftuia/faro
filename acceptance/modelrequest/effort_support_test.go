package modelrequest_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/engine"
)

func effortCatalog(t *testing.T) pricing.Catalog {
	t.Helper()
	doc := catalogDoc()
	for i := range doc.Models {
		switch string(doc.Models[i].ID) {
		case sonnetID:
			doc.Models[i].Efforts = contract.CatalogModelEfforts{
				"subscription": {contract.EffortLow, contract.EffortMedium, contract.EffortHigh, contract.EffortMax},
			}
		case geminiID:
			doc.Models[i].Efforts = contract.CatalogModelEfforts{
				"agy": {}, "opencode": {contract.EffortHigh},
			}
		}
	}
	c, err := pricing.New(doc)
	must(t, err)
	return c
}

// AC-1: a model request pinning an effort is refused at intake when no enabled candidate supports that effort for
// (cli, model); when a second candidate's CLI supports the effort, routing picks that candidate and records its effort.
func TestModelRequestRefusesUnsupportedEffortAndRoutesSupportedCandidate(t *testing.T) {
	t.Run("only-agy-serves-gemini-refuses-pinned-high-accepts-unpinned", func(t *testing.T) {
		f := newFixture(t)
		cfg := f.cfg
		cfg.Routing.Table = []contract.ConfigRoutingTableElem{
			{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("agy", geminiID, "none"),
				candidate("subscription", "opus", "high"),
			}},
			{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("subscription", "opus", "high"),
			}},
		}
		f.reloadWith(cfg, effortCatalog(t))

		refused(t, f.submit(studioToken, spec("gemini-high-refused", model(geminiID, "high")), http.StatusUnprocessableEntity),
			"model_unroutable", "")
		f.nothingRecorded("gemini-high-refused")

		r := f.claim(f.created(spec("gemini-none-ok", model(geminiID, ""))))
		want(t, "job route", f.jobRoute(r), "agy/"+geminiID+"/none")
		requireRoute(t, f.route(r.id), "agy", geminiID, "none", "google-main", "routing_table", geminiID)
		requireRoute(t, f.admittedRoute(r.task), "agy", geminiID, "none", "google-main", "routing_table", geminiID)
	})

	t.Run("pinned-high-skips-agy-for-opencode", func(t *testing.T) {
		f := newFixture(t)
		cfg := f.cfg
		cfg.Routing.Table = []contract.ConfigRoutingTableElem{
			{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("agy", geminiID, "none"),
				candidate("opencode", "gemini-3-pro", "none"),
			}},
			{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("subscription", "opus", "high"),
			}},
		}
		f.reloadWith(cfg, effortCatalog(t))

		r := f.claim(f.created(spec("gemini-high-open", model(geminiID, "high"))))
		want(t, "job route", f.jobRoute(r), "opencode/gemini-3-pro/high")
		requireRoute(t, f.route(r.id), "opencode", "gemini-3-pro", "high", "open-main", "routing_table", geminiID)
	})
}

// A role default is resolved before the route is recorded on the job, run and admission event.
func TestRouteResolutionOmitsUnsupportedEffortAndRecordsEffortUsed(t *testing.T) {
	f := newFixture(t)
	ceiling := []contract.Permission{contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb}
	sonnetRole := skillstest.Bridge(ceiling, "agent.run")
	sonnet := candidate("subscription", sonnetID, "high")
	sonnetRole.DefaultModel = &sonnet
	geminiRole := skillstest.Bridge(ceiling, "agent.run")
	agyGemini := candidate("agy", "gemini-3.1-pro-high", "high")
	geminiRole.DefaultModel = &agyGemini
	customRoles := skillstest.New(skillstest.Commit40('a'), skillstest.With(skillstest.Research(), map[string]contract.RoleBridge{
		"agent-run":  skillstest.Bridge(ceiling, "agent.run"),
		"sub-sonnet": sonnetRole,
		"agy-gemini": geminiRole,
	}))

	clock := func() time.Time { return f.now }
	f.cfg.Roles.RwAllowed = append(f.cfg.Roles.RwAllowed, "sub-sonnet", "agy-gemini")
	f.e = engine.NewWithBroker(f.db, f.cfg, customRoles, clock, nil, brokertest.NewFake(broker.Status("held")))
	must(t, f.e.ApplyConfig(t.Context(), revision, f.bodies))
	f.reloadWith(f.cfg, effortCatalog(t))
	f.write = api.NewWriteHandler(f.e, f.cfg)
	f.read = api.NewReadHandlerWith(f.db, f.cfg, api.ReadDeps{Now: clock, Roles: customRoles, Config: f.e.Config, Catalog: f.e.Catalog})

	s1 := spec("role-sub-sonnet", nil)
	s1["role"] = "sub-sonnet"
	r1 := f.claim(f.created(s1))
	want(t, "job route for subscription sonnet", f.jobRoute(r1), "subscription/"+sonnetID+"/high")
	requireRoute(t, f.route(r1.id), "subscription", sonnetID, "high", "claude-main", "role_default", "")
	requireRoute(t, f.admittedRoute(r1.task), "subscription", sonnetID, "high", "claude-main", "role_default", "")

	s2 := spec("role-agy-gemini", nil)
	s2["role"] = "agy-gemini"
	r2 := f.claim(f.created(s2))
	want(t, "job route for agy gemini", f.jobRoute(r2), "agy/gemini-3.1-pro-high/none")
	requireRoute(t, f.route(r2.id), "agy", "gemini-3.1-pro-high", "none", "google-main", "role_default", "")
	requireRoute(t, f.admittedRoute(r2.task), "agy", "gemini-3.1-pro-high", "none", "google-main", "role_default", "")
}
