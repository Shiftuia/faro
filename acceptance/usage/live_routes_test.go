package usage_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// Task 77980: the shipped catalog offers every model the live routing table routes to. Defaults for what the brief
// leaves open:
//   - "Shipped example routing tables" are the documented default rendering (acceptance/deploy/testdata/full.toml,
//     whose table minimal.toml inherits) and testdata/live-routing.toml, a copy of the deploy template's table
//     (that template lives in the automation repository, out of this checkout).
//   - A free model is marked by the catalog's existing rule: a price row whose input and output rates are zero, so
//     its cost reads 0 and not unpriced; no new catalog key.
//   - An opencode model's family is its vendor, never the reseller: not "opencode", and three vendors give three
//     families.

// routingTableFiles are the shipped example routing tables, by path from the module root.
var routingTableFiles = []string{
	"acceptance/deploy/testdata/full.toml",
	"acceptance/usage/testdata/live-routing.toml",
}

// routedModels reads the [[routing.table]] rows of a config file and returns each candidate's model.
func routedModels(t *testing.T, path string) []contract.Key {
	t.Helper()
	var raw map[string]any
	_, err := toml.Decode(string(shipped.Read(t, path)), &raw)
	must(t, err)
	asJSON, err := json.Marshal(raw)
	must(t, err)
	var doc struct {
		Routing struct {
			Table []contract.ConfigRoutingTableElem `json:"table"`
		} `json:"routing"`
	}
	must(t, json.Unmarshal(asJSON, &doc))
	var models []contract.Key
	for _, row := range doc.Routing.Table {
		for _, c := range row.Candidates {
			models = append(models, c.Model)
		}
	}
	if len(models) == 0 {
		t.Fatalf("%s routes to no model", path)
	}
	return models
}

func shippedCatalog(t *testing.T) pricing.Catalog {
	t.Helper()
	c, err := config.LoadModelCatalog(filepath.Join(shipped.Root(t), "config", "models.toml"))
	must(t, err)
	return c
}

// TestEveryModelAShippedRoutingTableNamesResolvesInTheCatalog pins AC-1: each model a shipped example routing
// table names, the live deploy table included, resolves in config/models.toml, so its stage costs never read
// unresolved.
func TestEveryModelAShippedRoutingTableNamesResolvesInTheCatalog(t *testing.T) {
	c := shippedCatalog(t)
	for _, path := range routingTableFiles {
		for _, model := range routedModels(t, path) {
			if _, ok := c.Resolve(model); !ok {
				t.Errorf("%s routes to %s, which config/models.toml does not resolve", path, model)
			}
			e := c.Estimate(model, invocation(shippedInForce, "", contract.Usage{InputTokens: 1000, OutputTokens: 1000}))
			for _, u := range e.Unpriced {
				if u.Reason == contract.UnpricedModelReasonUnresolved {
					t.Errorf("%s routes to %s, whose cost reads unresolved: %+v", path, model, e)
				}
			}
		}
	}
}

// TestTheCatalogOffersEveryLiveRoutedModel pins AC-1: GET /v1/models serves the catalog's models, and each model
// the live routing table routes to is there under its own id with its family and a label.
func TestTheCatalogOffersEveryLiveRoutedModel(t *testing.T) {
	c := shippedCatalog(t)
	offered := map[contract.Key]contract.ModelEntry{}
	for _, m := range c.Models() {
		offered[m.ID] = m
	}
	for id, family := range map[contract.Key]contract.Key{
		"gpt-6.3-astra":      "gpt",
		"gpt-6.2-astra":      "gpt",
		"gemini-4-neon-high": "gemini",
		"claude-sonnet-5-5":  "claude",
	} {
		m, ok := offered[id]
		if !ok {
			t.Errorf("GET /v1/models would not offer %s", id)
			continue
		}
		if m.Family != family || m.Label == "" {
			t.Errorf("%s is offered as family %q label %q; want family %s and a label", id, m.Family, m.Label, family)
		}
		if got, ok := c.Resolve(id); !ok || got != id {
			t.Errorf("%s resolves to %q, %v; want itself", id, got, ok)
		}
	}
}

// TestTheOpencodeFreeModelsAreOfferedByVendorAndCostNothing pins AC-1: each opencode free model is offered under
// the id opencode reports, grouped by its vendor's family, and marked free: its price in force makes a run's
// input and output cost exactly 0, never unpriced.
func TestTheOpencodeFreeModelsAreOfferedByVendorAndCostNothing(t *testing.T) {
	c := shippedCatalog(t)
	offered := map[contract.Key]contract.ModelEntry{}
	for _, m := range c.Models() {
		offered[m.ID] = m
	}
	families := map[contract.Key]contract.Key{}
	for _, id := range []contract.Key{
		"opencode/deepseek-v4.1-flash-free",
		"opencode/mimo-v2.6-flash-free",
		"opencode/hy4-flash-free",
	} {
		m, ok := offered[id]
		if !ok {
			t.Errorf("GET /v1/models would not offer %s", id)
			continue
		}
		if m.Family == "" || m.Family == "opencode" || m.Label == "" {
			t.Errorf("%s is offered as family %q label %q; want its vendor's family and a label", id, m.Family, m.Label)
		}
		if other, seen := families[m.Family]; seen {
			t.Errorf("%s and %s share family %s; want one family per vendor", other, id, m.Family)
		}
		families[m.Family] = id
		e := c.Estimate(id, invocation(inForce, "", contract.Usage{InputTokens: 1000000, OutputTokens: 1000000}))
		wantUnpriced(t, e)
		wantUSD(t, e, "0")
		wantLowerBound(t, e, false)
	}
}
