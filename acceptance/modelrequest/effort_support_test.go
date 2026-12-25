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
				"agy":          {},
			}
		case geminiID:
			doc.Models[i].Efforts = contract.CatalogModelEfforts{
				"agy": {contract.EffortLow, contract.EffortMedium, contract.EffortHigh, contract.EffortXhigh},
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
	t.Run("only-agy-serves-sonnet-refuses-pinned-high-accepts-unpinned", func(t *testing.T) {
		f := newFixture(t)
		cfg := f.cfg
		cfg.Routing.Table = []contract.ConfigRoutingTableElem{
			{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("agy", sonnetID, "none"),
				candidate("subscription", "opus", "high"),
			}},
			{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("subscription", "opus", "high"),
			}},
		}
		f.reloadWith(cfg, effortCatalog(t))

		refused(t, f.submit(studioToken, spec("sonnet-high-refused", model(sonnetID, "high")), http.StatusUnprocessableEntity),
			"model_unroutable", "")
		f.nothingRecorded("sonnet-high-refused")

		r := f.claim(f.created(spec("sonnet-none-ok", model(sonnetID, ""))))
		want(t, "job route", f.jobRoute(r), "agy/"+sonnetID+"/none")
		requireRoute(t, f.route(r.id), "agy", sonnetID, "none", "google-main", "routing_table", sonnetID)
		requireRoute(t, f.admittedRoute(r.task), "agy", sonnetID, "none", "google-main", "routing_table", sonnetID)
	})

	t.Run("both-clis-serve-sonnet-pinned-high-skips-agy-for-subscription", func(t *testing.T) {
		f := newFixture(t)
		cfg := f.cfg
		cfg.Routing.Table = []contract.ConfigRoutingTableElem{
			{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("agy", sonnetID, "none"),
				candidate("subscription", "sonnet", "medium"),
			}},
			{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				candidate("subscription", "opus", "high"),
			}},
		}
		f.reloadWith(cfg, effortCatalog(t))

		r := f.claim(f.created(spec("sonnet-high-sub", model(sonnetID, "high"))))
		want(t, "job route", f.jobRoute(r), "subscription/sonnet/high")
		requireRoute(t, f.route(r.id), "subscription", "sonnet", "high", "claude-main", "routing_table", sonnetID)
	})
}

// AC-1: when route resolution encounters an effort a (cli, model) does not support (such as a role default from
// agent-skills pinning high on agy + claude-sonnet-5-5), admission resolves it to "none" and records "none" on the
// stage run, stage_run.admitted and start_job; a supported effort on Gemini stays "high".
func TestRouteResolutionOmitsUnsupportedEffortAndRecordsEffortUsed(t *testing.T) {
	f := newFixture(t)
	ceiling := []contract.Permission{contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb}
	agyRole := skillstest.Bridge(ceiling, "agent.run")
	agySonnet := candidate("agy", sonnetID, "high")
	agyRole.DefaultModel = &agySonnet
	geminiRole := skillstest.Bridge(ceiling, "agent.run")
	agyGemini := candidate("agy", "gemini-3.1-pro-high", "high")
	geminiRole.DefaultModel = &agyGemini
	customRoles := skillstest.New(skillstest.Commit40('a'), skillstest.With(skillstest.Research(), map[string]contract.RoleBridge{
		"agent-run":  skillstest.Bridge(ceiling, "agent.run"),
		"agy-sonnet": agyRole,
		"agy-gemini": geminiRole,
	}))

	clock := func() time.Time { return f.now }
	f.cfg.Roles.RwAllowed = append(f.cfg.Roles.RwAllowed, "agy-sonnet", "agy-gemini")
	f.cfg.Routing.Accounts[1].MaxConcurrent = 2
	f.e = engine.NewWithBroker(f.db, f.cfg, customRoles, clock, nil, brokertest.NewFake(broker.Status("held")))
	must(t, f.e.ApplyConfig(t.Context(), revision, f.bodies))
	f.reloadWith(f.cfg, effortCatalog(t))
	f.write = api.NewWriteHandler(f.e, f.cfg)
	f.read = api.NewReadHandlerWith(f.db, f.cfg, api.ReadDeps{Now: clock, Roles: customRoles, Config: f.e.Config, Catalog: f.e.Catalog})

	s1 := spec("role-agy-sonnet", nil)
	s1["role"] = "agy-sonnet"
	r1 := f.claim(f.created(s1))
	want(t, "job route for agy sonnet", f.jobRoute(r1), "agy/"+sonnetID+"/none")
	requireRoute(t, f.route(r1.id), "agy", sonnetID, "none", "google-main", "role_default", "")
	requireRoute(t, f.admittedRoute(r1.task), "agy", sonnetID, "none", "google-main", "role_default", "")

	s2 := spec("role-agy-gemini", nil)
	s2["role"] = "agy-gemini"
	r2 := f.claim(f.created(s2))
	want(t, "job route for agy gemini", f.jobRoute(r2), "agy/gemini-3.1-pro-high/high")
	requireRoute(t, f.route(r2.id), "agy", "gemini-3.1-pro-high", "high", "google-main", "role_default", "")
}
