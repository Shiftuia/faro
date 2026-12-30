package usage_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// AC-1: a model's efforts map declares the efforts each CLI accepts (empty list means no effort flag).
// Invalid CLI keys, unknown efforts, "none" inside an effort list, and duplicate efforts are refused naming the model.
func TestCatalogRefusesInvalidEffortDeclarations(t *testing.T) {
	const validTOML = `[[models]]
id = "claude-sonnet-5-5"
provider = "anthropic"
family = "claude"
label = "Claude Sonnet 5.5"
aliases = []
efforts = { subscription = ["low", "medium", "high", "max"] }

[[models]]
id = "gemini-4-neon-high"
provider = "google"
family = "gemini"
label = "Gemini 4 Neon"
aliases = []
efforts = { agy = [] }

[[prices]]
model = "claude-sonnet-5-5"
effective_from = "2026-11-24"
source = "https://example.test/pricing"
note = "list price, checked 2026-12-25"
usd_per_mtok = { input = "2", output = "10" }
`
	if _, err := config.LoadModelCatalog(writeCatalog(t, validTOML)); err != nil {
		t.Fatalf("valid effort declarations refused: %v", err)
	}

	for _, tc := range []struct {
		name    string
		efforts contract.CatalogModelEfforts
		names   []string
	}{
		{"invalid cli key with space", contract.CatalogModelEfforts{"bad cli": {contract.EffortHigh}}, []string{string(opus), "bad cli"}},
		{"empty cli key", contract.CatalogModelEfforts{"": {contract.EffortHigh}}, []string{string(opus)}},
		{"unknown effort", contract.CatalogModelEfforts{"agy": {"turbo"}}, []string{string(opus), "agy", "turbo"}},
		{"none inside supported list", contract.CatalogModelEfforts{"agy": {contract.EffortNone}}, []string{string(opus), "agy", "none"}},
		{"duplicate effort", contract.CatalogModelEfforts{"agy": {contract.EffortHigh, contract.EffortHigh}}, []string{string(opus), "agy", "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := baseCatalog()
			c.Models[0].Efforts = tc.efforts
			_, err := pricing.New(c)
			if err == nil {
				t.Fatalf("invalid efforts %+v accepted", tc.efforts)
			}
			for _, want := range tc.names {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			}
		})
	}
}

// Only Gemini has an agy effort declaration. Its model ids already select effort.
func TestShippedCatalogDeclaresAgyEffortSupport(t *testing.T) {
	_, doc := decodeShippedCatalog(t)
	byID := map[contract.Key]contract.CatalogModel{}
	for _, m := range doc.Models {
		byID[m.ID] = m
	}

	sonnet55, ok := byID["claude-sonnet-5-5"]
	if !ok {
		t.Fatal("config/models.toml lacks claude-sonnet-5-5")
	}
	for _, m := range doc.Models {
		if _, ok := m.Efforts["agy"]; ok && m.Family != "gemini" {
			t.Errorf("%s (%s) still declares efforts for agy", m.ID, m.Family)
		}
	}
	subSonnet := sonnet55.Efforts["subscription"]
	for _, e := range []contract.Effort{contract.EffortLow, contract.EffortMedium, contract.EffortHigh, contract.EffortMax} {
		if !slices.Contains(subSonnet, e) {
			t.Errorf("claude-sonnet-5-5 efforts[subscription] = %v, want %s", subSonnet, e)
		}
	}

	for _, id := range []contract.Key{"gemini-4-neon-high", "gemini-3.1-pro-preview"} {
		m, ok := byID[id]
		if !ok {
			t.Errorf("config/models.toml lacks %s", id)
			continue
		}
		agyEfforts, present := m.Efforts["agy"]
		if !present || len(agyEfforts) != 0 {
			t.Errorf("%s efforts[agy] = %v (present=%v), want an explicit empty list", id, agyEfforts, present)
		}
	}
}
