package usage_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// TestAnAliasAndTheReportedNameResolveToOneModel pins AC-2: the route's alias
// and the name the CLI reports resolve by exact match to one canonical model and
// one price; a name differing only in case is no match.
func TestAnAliasAndTheReportedNameResolveToOneModel(t *testing.T) {
	c := catalog(t, baseCatalog())
	for _, name := range []contract.Key{opusAlias, opus} {
		id, ok := c.Resolve(name)
		if !ok || id != opus {
			t.Fatalf("Resolve(%s) = %s, %v; want %s", name, id, ok, opus)
		}
	}
	if id, ok := c.Resolve("Opus"); ok {
		t.Fatalf("Resolve(Opus) = %s; want no match", id)
	}
	byRoute := c.Estimate(opusAlias, invocation(inForce, "", tokens()))
	byReport := c.Estimate("some-other-route-model", invocation(inForce, opus, tokens()))
	for _, e := range []contract.CostEstimate{byRoute, byReport} {
		wantUSD(t, e, "0.0625")
		wantLowerBound(t, e, false)
		wantUnpriced(t, e)
	}
}

// TestACodexInvocationWithoutReportedCostGetsAnEstimate pins AC-3: a CLI that
// reports neither cost nor model (codex, agy) is priced through its route's
// alias, and the recorded cost_usd stays null beside the estimate.
func TestACodexInvocationWithoutReportedCostGetsAnEstimate(t *testing.T) {
	c := catalog(t, baseCatalog())
	inv := invocation(inForce, "", tokens())
	e := c.Estimate("codex-route", inv)
	// 1000 x 1.25 + 2000 x 10 + 10000 x 0.125 = 22500 micro-USD; the 400 cache
	// writes have no rate, so the figure is a lower bound.
	wantUSD(t, e, "0.0225")
	wantLowerBound(t, e, true)
	if inv.Usage.CostUSD != nil {
		t.Fatalf("estimating wrote cost_usd %s into the invocation", *inv.Usage.CostUSD)
	}
}

// TestAnUnresolvedReportedNameIsShownNeverGuessed pins AC-2: a reported name
// the catalog lacks gives a null estimate naming it unresolved, even when the
// route's model would resolve; the empty catalog resolves nothing.
func TestAnUnresolvedReportedNameIsShownNeverGuessed(t *testing.T) {
	c := catalog(t, baseCatalog())
	e := c.Estimate(opusAlias, invocation(inForce, "claude-opus-9-9", tokens()))
	wantUSD(t, e, "")
	wantLowerBound(t, e, false)
	wantUnpriced(t, e, unresolved("claude-opus-9-9"))

	var empty pricing.Catalog
	e = empty.Estimate(opusAlias, invocation(inForce, "", tokens()))
	wantUSD(t, e, "")
	wantUnpriced(t, e, unresolved(opusAlias))
	if _, ok := empty.Resolve(opus); ok {
		t.Fatal("the empty catalog resolved a name")
	}
}

// TestAPriceChangeOnDayDRepricesOnlyFromD pins AC-2 and AC-3: a row effective
// on D prices invocations started from D 00:00Z on; earlier ones keep the
// earlier row, whatever order the rows are listed in.
func TestAPriceChangeOnDayDRepricesOnlyFromD(t *testing.T) {
	cut := contract.CatalogPrice{
		Model: opus, EffectiveFrom: "2026-12-10", Source: "https://example.test/pricing", Note: "price cut",
		USDPerMtok: contract.PriceRates{Input: "3", Output: "15", CacheRead: rate("0.3"), CacheWrite: rate("3.75")},
	}
	for name, rows := range map[string][]contract.CatalogPrice{
		"in date order":    {opusPrice(), cut},
		"newest row first": {cut, opusPrice()},
	} {
		t.Run(name, func(t *testing.T) {
			cat := baseCatalog()
			cat.Prices = append(rows, cat.Prices[1])
			c := catalog(t, cat)
			for _, tc := range []struct{ started, usd string }{
				{"2026-11-24T00:00:00Z", "0.0625"},
				{"2026-12-09T23:59:59.999999999Z", "0.0625"},
				{"2026-12-10T00:00:00Z", "0.0375"},
				{"2026-12-17T12:00:00Z", "0.0375"},
			} {
				e := c.Estimate(opusAlias, invocation(tc.started, "", tokens()))
				wantUSD(t, e, tc.usd)
				wantUnpriced(t, e)
			}
		})
	}
}

// TestNoPriceInForceGivesNull pins AC-2: an invocation before a model's first
// row, or of a model with no row, has a null estimate naming the model's name
// as recorded with no_price.
func TestNoPriceInForceGivesNull(t *testing.T) {
	cat := baseCatalog()
	cat.Models = append(cat.Models, contract.CatalogModel{ID: "unpriced-model", Provider: "google"})
	c := catalog(t, cat)
	e := c.Estimate(opusAlias, invocation("2026-11-23T23:59:59Z", "", tokens()))
	wantUSD(t, e, "")
	wantUnpriced(t, e, noPrice(opusAlias))
	e = c.Estimate("route-model", invocation(inForce, "unpriced-model", tokens()))
	wantUSD(t, e, "")
	wantUnpriced(t, e, noPrice("unpriced-model"))
}

// TestPartialUsageGivesALowerBound pins AC-2: partial usage is priced as
// recorded and marked lower-bound; so are tokens of a class the row has no rate
// for, and only when there are such tokens.
func TestPartialUsageGivesALowerBound(t *testing.T) {
	c := catalog(t, baseCatalog())
	partial := tokens()
	partial.Partial = true
	e := c.Estimate(opusAlias, invocation(inForce, "", partial))
	wantUSD(t, e, "0.0625")
	wantLowerBound(t, e, true)

	noCacheWrites := tokens()
	noCacheWrites.CacheWriteTokens = 0
	e = c.Estimate("codex-route", invocation(inForce, "", noCacheWrites))
	wantUSD(t, e, "0.0225")
	wantLowerBound(t, e, false)
}

// TestEstimateIsExact pins AC-2: money is exact decimal arithmetic, never
// float: one token at 0.3 per million is 0.0000003, three at 0.1 the same.
func TestEstimateIsExact(t *testing.T) {
	cat := contract.ModelCatalog{
		Models: []contract.CatalogModel{{ID: "tiny", Provider: "openai"}},
		Prices: []contract.CatalogPrice{{
			Model: "tiny", EffectiveFrom: "2026-01-01", Source: "https://example.test/tiny", Note: "exactness",
			USDPerMtok: contract.PriceRates{Input: "0.3", Output: "0.1"},
		}},
	}
	c := catalog(t, cat)
	wantUSD(t, c.Estimate("tiny", invocation(inForce, "", contract.Usage{InputTokens: 1})), "0.0000003")
	wantUSD(t, c.Estimate("tiny", invocation(inForce, "", contract.Usage{OutputTokens: 3})), "0.0000003")
	var parts []contract.CostEstimate
	for range 10 {
		parts = append(parts, c.Estimate("tiny", invocation(inForce, "", contract.Usage{OutputTokens: 1})))
	}
	wantUSD(t, pricing.Sum(parts...), "0.000001")
}

// TestReasoningIsPricedApartOnlyWhenTheRowSaysSo pins AC-2: reasoning tokens
// are part of output; a row with a reasoning rate prices them at it and the
// rest of output at the output rate, a row without one prices all output alike.
func TestReasoningIsPricedApartOnlyWhenTheRowSaysSo(t *testing.T) {
	cat := baseCatalog()
	apart := cat.Prices[0]
	apart.USDPerMtok.Reasoning = rate("40")
	cat.Prices[0] = apart
	split := catalog(t, cat)
	plain := catalog(t, baseCatalog())
	u := contract.Usage{OutputTokens: 2000, ReasoningTokens: ptr(500)}
	// 1500 x 25 + 500 x 40 = 57500 micro-USD.
	wantUSD(t, split.Estimate(opusAlias, invocation(inForce, "", u)), "0.0575")
	wantUSD(t, plain.Estimate(opusAlias, invocation(inForce, "", u)), "0.05")
	u.ReasoningTokens = nil
	wantUSD(t, split.Estimate(opusAlias, invocation(inForce, "", u)), "0.05")
}

// TestSumMarksALowerBoundAndListsUnpriced pins AC-2: a run's or task's sum is
// exact over the priced parts, a lower bound when any part is unpriced or
// lower-bound, and lists each unpriced name and reason once, sorted; with no
// priced part it is null, and the list is [] rather than null when empty.
func TestSumMarksALowerBoundAndListsUnpriced(t *testing.T) {
	c := catalog(t, baseCatalog())
	priced := c.Estimate(opusAlias, invocation(inForce, "", tokens()))
	x := c.Estimate(opusAlias, invocation(inForce, "x-model", tokens()))
	a := c.Estimate("a-model", invocation(inForce, "", tokens()))
	early := c.Estimate(opusAlias, invocation("2026-01-01T00:00:00Z", "", tokens()))
	mixed := pricing.Sum(x, priced, early, x, a, priced)
	wantUSD(t, mixed, "0.125")
	wantLowerBound(t, mixed, true)
	wantUnpriced(t, mixed, unresolved("a-model"), noPrice(opusAlias), unresolved("x-model"))

	none := pricing.Sum(x, a)
	wantUSD(t, none, "")
	wantLowerBound(t, none, false)
	wantUnpriced(t, none, unresolved("a-model"), unresolved("x-model"))

	partial := tokens()
	partial.Partial = true
	wantLowerBound(t, pricing.Sum(priced, c.Estimate(opusAlias, invocation(inForce, "", partial))), true)

	for _, e := range []contract.CostEstimate{pricing.Sum(), priced} {
		raw, err := json.Marshal(e)
		must(t, err)
		if !strings.Contains(string(raw), `"unpriced":[]`) {
			t.Fatalf("estimate %s: want unpriced []", raw)
		}
	}
	wantUSD(t, pricing.Sum(), "")
}
