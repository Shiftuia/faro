package usage_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// TestCatalogRefusesABadRowNamingIt pins AC-2: every semantic refusal of a
// catalog names the row it refuses, by its model id and, for a price, its
// date; a free model's zero rate is no refusal.
func TestCatalogRefusesABadRowNamingIt(t *testing.T) {
	price := func(edit func(*contract.CatalogPrice)) func(*contract.ModelCatalog) {
		return func(c *contract.ModelCatalog) {
			p := opusPrice()
			p.EffectiveFrom = "2026-12-01"
			edit(&p)
			c.Prices = append(c.Prices, p)
		}
	}
	for _, tc := range []struct {
		name  string
		edit  func(*contract.ModelCatalog)
		names []string
	}{
		{"a duplicate model id", func(c *contract.ModelCatalog) {
			c.Models = append(c.Models, contract.CatalogModel{ID: opus, Provider: "anthropic"})
		}, []string{string(opus)}},
		{"an alias that is another model's id", func(c *contract.ModelCatalog) {
			c.Models[1].Aliases = append(c.Models[1].Aliases, opus)
		}, []string{string(opus)}},
		{"an alias two models share", func(c *contract.ModelCatalog) {
			c.Models[1].Aliases = append(c.Models[1].Aliases, opusAlias)
		}, []string{string(opusAlias)}},
		{"a price of an unknown model", price(func(p *contract.CatalogPrice) { p.Model = "ghost-model" }),
			[]string{"ghost-model", "2026-12-01"}},
		{"a price naming an alias, not the id", price(func(p *contract.CatalogPrice) { p.Model = opusAlias }),
			[]string{string(opusAlias), "2026-12-01"}},
		{"two prices of one model on one day", price(func(p *contract.CatalogPrice) { p.EffectiveFrom = "2026-11-24" }),
			[]string{string(opus), "2026-11-24"}},
		{"an impossible date", price(func(p *contract.CatalogPrice) { p.EffectiveFrom = "2026-13-01" }),
			[]string{string(opus), "2026-13-01"}},
		{"a date not written YYYY-MM-DD", price(func(p *contract.CatalogPrice) { p.EffectiveFrom = "2026/12/01" }),
			[]string{string(opus), "2026/12/01"}},
		{"a negative rate", price(func(p *contract.CatalogPrice) { p.USDPerMtok.Input = "-1" }),
			[]string{string(opus), "2026-12-01"}},
		{"a rate that is no number", price(func(p *contract.CatalogPrice) { p.USDPerMtok.Output = "abc" }),
			[]string{string(opus), "2026-12-01"}},
		{"a fraction rate", price(func(p *contract.CatalogPrice) { p.USDPerMtok.CacheRead = rate("1/3") }),
			[]string{string(opus), "2026-12-01"}},
		{"an infinite rate", price(func(p *contract.CatalogPrice) { p.USDPerMtok.CacheWrite = rate("Inf") }),
			[]string{string(opus), "2026-12-01"}},
		{"a plain-http source", price(func(p *contract.CatalogPrice) { p.Source = "http://example.test/pricing" }),
			[]string{string(opus), "2026-12-01"}},
		{"a source that is no URL", price(func(p *contract.CatalogPrice) { p.Source = "see the pricing page" }),
			[]string{string(opus), "2026-12-01"}},
		{"an empty note", price(func(p *contract.CatalogPrice) { p.Note = "" }),
			[]string{string(opus), "2026-12-01"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := baseCatalog()
			tc.edit(&c)
			_, err := pricing.New(c)
			if err == nil {
				t.Fatal("the catalog was accepted")
			}
			for _, n := range tc.names {
				if !strings.Contains(err.Error(), n) {
					t.Errorf("error %q does not name %q", err, n)
				}
			}
		})
	}
	free := baseCatalog()
	free.Prices[1].USDPerMtok = contract.PriceRates{Input: "0", Output: "0.000"}
	c := catalog(t, free)
	e := c.Estimate(codex, invocation(inForce, "", tokens()))
	wantUSD(t, e, "0")
	wantLowerBound(t, e, true) // cache tokens without a rate
}

const goodTOML = `[[models]]
id = "claude-opus-5-5"
provider = "anthropic"
family = "claude"
label = "Claude Opus 5.5"
aliases = ["opus"]

[[prices]]
model = "claude-opus-5-5"
effective_from = "2026-11-24"
source = "https://example.test/pricing"
note = "list price, checked 2026-12-18"
usd_per_mtok = { input = "5", output = "25", cache_read = "0.5", cache_write = "6.25" }
`

func writeCatalog(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.toml")
	must(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// TestLoadModelCatalogReadsTOMLStrictly pins AC-2: the catalog file is TOML with
// rates as decimal strings; it loads into the catalog the estimates use, and a
// float rate, an unknown key or a bad row refuses the file naming what is wrong.
func TestLoadModelCatalogReadsTOMLStrictly(t *testing.T) {
	c, err := config.LoadModelCatalog(writeCatalog(t, goodTOML))
	must(t, err)
	wantUSD(t, c.Estimate(opusAlias, invocation(inForce, "", tokens())), "0.0625")

	for name, tc := range map[string]struct{ body, names string }{
		"a float rate":     {strings.Replace(goodTOML, `input = "5"`, `input = 5.0`, 1), "input"},
		"an unknown key":   {strings.Replace(goodTOML, `note =`, "currency = \"EUR\"\nnote =", 1), "currency"},
		"a bad row":        {strings.Replace(goodTOML, `"6.25"`, `"-6.25"`, 1), "2026-11-24"},
		"a missing family": {strings.Replace(goodTOML, "family = \"claude\"\n", "", 1), "family"},
		"a missing label":  {strings.Replace(goodTOML, "label = \"Claude Opus 5.5\"\n", "", 1), "label"},
		"a missing source": {strings.Replace(goodTOML, "source = \"https://example.test/pricing\"\n", "", 1), "source"},
		"not TOML":         {"[[models]\n", "models.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := config.LoadModelCatalog(writeCatalog(t, tc.body))
			if err == nil {
				t.Fatal("the file was accepted")
			}
			if !strings.Contains(err.Error(), tc.names) {
				t.Errorf("error %q does not name %q", err, tc.names)
			}
		})
	}
	if _, err := config.LoadModelCatalog(filepath.Join(t.TempDir(), "absent.toml")); err == nil {
		t.Fatal("a missing file was accepted")
	}
}

// TestTheShippedCatalogLoadsAndPricesEveryShippedRoute pins AC-2 and AC-3: the
// faro-owned config/models.toml loads; each of its models with a price row has a price
// in force on the analysis date from a provider's https page with an as-of note (a
// subscription-only model has no row); the route
// alias and the reported Claude name resolve to one model; Anthropic, OpenAI
// (codex) and Google (agy) models are all priced.
func TestTheShippedCatalogLoadsAndPricesEveryShippedRoute(t *testing.T) {
	path := filepath.Join(shipped.Root(t), "config", "models.toml")
	c, err := config.LoadModelCatalog(path)
	must(t, err)
	var raw map[string]any
	_, err = toml.Decode(string(shipped.Read(t, "config/models.toml")), &raw)
	must(t, err)
	asJSON, err := json.Marshal(raw)
	must(t, err)
	var doc contract.ModelCatalog
	strict := json.NewDecoder(bytes.NewReader(asJSON))
	strict.DisallowUnknownFields()
	must(t, strict.Decode(&doc))
	if len(doc.Models) == 0 {
		t.Fatal("config/models.toml has no model")
	}
	priced := map[contract.Key]bool{}
	for _, p := range doc.Prices {
		priced[p.Model] = true
	}
	pricedProviders := map[contract.Key]bool{}
	for _, m := range doc.Models {
		for _, name := range append([]contract.Key{m.ID}, m.Aliases...) {
			id, ok := c.Resolve(name)
			if !ok || id != m.ID {
				t.Errorf("%s resolves to %q, %v; want %s", name, id, ok, m.ID)
			}
		}
		// A subscription-only model has no public list price and so no row (task 77980); a model with rows has
		// one in force.
		if !priced[m.ID] {
			continue
		}
		e := c.Estimate(m.ID, invocation(shippedInForce, "", contract.Usage{InputTokens: 1000000, OutputTokens: 1000000}))
		if e.USD == nil || len(e.Unpriced) != 0 {
			t.Errorf("%s has no price in force on %s: %+v", m.ID, shippedInForce, e)
		}
		pricedProviders[m.Provider] = true
	}
	for _, p := range doc.Prices {
		if !strings.HasPrefix(p.Source, "https://") || strings.TrimSpace(p.Note) == "" {
			t.Errorf("price %s %s: want an https source and a note, got %q, %q", p.Model, p.EffectiveFrom, p.Source, p.Note)
		}
	}
	for _, want := range []contract.Key{"anthropic", "openai", "google"} {
		if !pricedProviders[want] {
			t.Errorf("config/models.toml prices no %s model", want)
		}
	}
	alias, okAlias := c.Resolve(opusAlias)
	reported, okReported := c.Resolve(opus56)
	if !okAlias || !okReported || alias != reported {
		t.Fatalf("route %s -> %s, %v; reported %s -> %s, %v; want one model", opusAlias, alias, okAlias, opus56, reported, okReported)
	}
}
