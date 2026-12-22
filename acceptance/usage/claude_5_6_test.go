package usage_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

const anthropicPricingSource = "https://platform.claude.com/docs/en/about-claude/pricing"

// decodeShippedCatalog loads config/models.toml through config.LoadModelCatalog and decodes its raw TOML document so
// tests can check both runtime resolution/pricing and catalog metadata (provider, aliases, price source and note).
func decodeShippedCatalog(t *testing.T) (pricing.Catalog, contract.ModelCatalog) {
	t.Helper()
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
	return c, doc
}

// TestShippedCatalogAddsClaude56MovesAliasesAndKeeps55History pins AC-1 (task 80876): config/models.toml adds
// claude-opus-5-6 and claude-sonnet-5-6 (provider anthropic, family claude, labels), moves the opus and sonnet
// aliases to them, and keeps claude-opus-5-5 and claude-sonnet-5-5 without aliases so history stays resolvable.
func TestShippedCatalogAddsClaude56MovesAliasesAndKeeps55History(t *testing.T) {
	c, doc := decodeShippedCatalog(t)
	byID := map[contract.Key]contract.CatalogModel{}
	for _, m := range doc.Models {
		byID[m.ID] = m
	}
	offered := map[contract.Key]contract.ModelEntry{}
	for _, m := range c.Models() {
		offered[m.ID] = m
	}
	for _, tc := range []struct {
		id, alias contract.Key
		label     string
	}{
		{opus56, opusAlias, "Claude Opus 5.6"},
		{sonnet56, sonnetAlias, "Claude Sonnet 5.6"},
	} {
		m, ok := byID[tc.id]
		if !ok {
			t.Errorf("config/models.toml lacks %s", tc.id)
			continue
		}
		if m.Provider != "anthropic" || m.Family != "claude" || m.Label != tc.label {
			t.Errorf("%s = provider %q family %q label %q; want anthropic, claude, %q", tc.id, m.Provider, m.Family, m.Label, tc.label)
		}
		if !slices.Contains(m.Aliases, tc.alias) {
			t.Errorf("%s aliases = %v; want %q", tc.id, m.Aliases, tc.alias)
		}
		if got, ok := c.Resolve(tc.alias); !ok || got != tc.id {
			t.Errorf("Resolve(%s) = %q, %v; want %s", tc.alias, got, ok, tc.id)
		}
		if got, ok := c.Resolve(tc.id); !ok || got != tc.id {
			t.Errorf("Resolve(%s) = %q, %v; want %s", tc.id, got, ok, tc.id)
		}
		if e, ok := offered[tc.id]; !ok || e.Family != "claude" || e.Label != tc.label {
			t.Errorf("Models()[%s] = %+v, %v; want family claude label %q", tc.id, e, ok, tc.label)
		}
	}
	for _, tc := range []struct {
		id    contract.Key
		label string
	}{
		{opus, "Claude Opus 5.5"},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5"},
	} {
		m, ok := byID[tc.id]
		if !ok {
			t.Errorf("config/models.toml dropped historical model %s", tc.id)
			continue
		}
		if m.Provider != "anthropic" || m.Family != "claude" || m.Label != tc.label {
			t.Errorf("%s = provider %q family %q label %q; want anthropic, claude, %q", tc.id, m.Provider, m.Family, m.Label, tc.label)
		}
		if len(m.Aliases) != 0 {
			t.Errorf("%s still owns aliases %v; want none", tc.id, m.Aliases)
		}
		if got, ok := c.Resolve(tc.id); !ok || got != tc.id {
			t.Errorf("Resolve(%s) = %q, %v; want %s", tc.id, got, ok, tc.id)
		}
	}
}

// TestShippedCatalogPricesClaude56AndHistorical55Runs pins AC-1 (task 80876): both 5.6 models carry dated [[prices]]
// rows citing Anthropic's pricing page with exact input, output, cache_read and 5-minute cache_write rates in force on
// launch day (2026-12-21), pricing both route aliases and ModelReported runs, while historical 5.5 runs stay priced.
func TestShippedCatalogPricesClaude56AndHistorical55Runs(t *testing.T) {
	c, doc := decodeShippedCatalog(t)
	cited := map[contract.Key]bool{}
	for _, p := range doc.Prices {
		if p.Source == anthropicPricingSource && strings.TrimSpace(p.Note) != "" {
			cited[p.Model] = true
		}
	}
	for _, tc := range []struct {
		id, alias                               contract.Key
		in, out, cacheRead, cacheWrite, typical string
	}{
		{opus56, opusAlias, "4", "20", "0.2", "5", "0.048"},
		{sonnet56, sonnetAlias, "2", "10", "0.1", "2.5", "0.024"},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			if !cited[tc.id] {
				t.Errorf("%s has no [[prices]] row citing %s with a note", tc.id, anthropicPricingSource)
			}
			for _, rateCheck := range []struct {
				name string
				u    contract.Usage
				usd  string
			}{
				{"input", contract.Usage{InputTokens: 1000000}, tc.in},
				{"output", contract.Usage{OutputTokens: 1000000}, tc.out},
				{"cache_read", contract.Usage{CacheReadTokens: 1000000}, tc.cacheRead},
				{"cache_write", contract.Usage{CacheWriteTokens: 1000000}, tc.cacheWrite},
			} {
				e := c.Estimate(tc.alias, invocation(shippedInForce, tc.id, rateCheck.u))
				wantUnpriced(t, e)
				wantLowerBound(t, e, false)
				wantUSD(t, e, rateCheck.usd)
			}
			for _, e := range []contract.CostEstimate{
				c.Estimate(tc.alias, invocation(shippedInForce, "", tokens())),
				c.Estimate("other-route", invocation(shippedInForce, tc.id, tokens())),
			} {
				wantUnpriced(t, e)
				wantLowerBound(t, e, false)
				wantUSD(t, e, tc.typical)
			}
		})
	}
	for _, tc := range []struct {
		route, reported contract.Key
		usd             string
	}{
		{opusAlias, opus, "0.048"},
		{sonnetAlias, "claude-sonnet-5-5", "0.024"},
	} {
		e := c.Estimate(tc.route, invocation(inForce, tc.reported, tokens()))
		wantUnpriced(t, e)
		wantLowerBound(t, e, false)
		wantUSD(t, e, tc.usd)
	}
}
