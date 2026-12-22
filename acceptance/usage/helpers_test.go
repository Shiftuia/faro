package usage_test

import (
	"math/big"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

const (
	opus        contract.Key = "claude-opus-5-5"
	opus56      contract.Key = "claude-opus-5-6"
	opusAlias   contract.Key = "opus"
	sonnet56    contract.Key = "claude-sonnet-5-6"
	sonnetAlias contract.Key = "sonnet"
	codex       contract.Key = "gpt-5.5-codex"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rate(s string) *contract.PriceRate {
	r := contract.PriceRate(s)
	return &r
}

func ptr[T any](v T) *T { return &v }

// opusPrice is the first opus row: in force from 2026-11-24.
func opusPrice() contract.CatalogPrice {
	return contract.CatalogPrice{
		Model: opus, EffectiveFrom: "2026-11-24", Source: "https://example.test/pricing", Note: "list price, checked 2026-12-18",
		USDPerMtok: contract.PriceRates{Input: "5", Output: "25", CacheRead: rate("0.5"), CacheWrite: rate("6.25")},
	}
}

// baseCatalog holds opus with its alias and codex with one row each.
func baseCatalog() contract.ModelCatalog {
	return contract.ModelCatalog{
		Models: []contract.CatalogModel{
			{ID: opus, Provider: "anthropic", Aliases: []contract.Key{opusAlias}},
			{ID: codex, Provider: "openai", Aliases: []contract.Key{"codex-route"}},
		},
		Prices: []contract.CatalogPrice{
			opusPrice(),
			{
				Model: codex, EffectiveFrom: "2026-11-01", Source: "https://example.test/openai", Note: "list price",
				USDPerMtok: contract.PriceRates{Input: "1.25", Output: "10", CacheRead: rate("0.125")},
			},
		},
	}
}

func catalog(t *testing.T, c contract.ModelCatalog) pricing.Catalog {
	t.Helper()
	got, err := pricing.New(c)
	must(t, err)
	return got
}

// tokens is the usage every priced case uses unless it says otherwise:
// 1000 input, 2000 output, 10000 cache read, 400 cache write. At the first opus
// row that is 0.005 + 0.05 + 0.005 + 0.0025 = 0.0625 USD.
func tokens() contract.Usage {
	return contract.Usage{InputTokens: 1000, OutputTokens: 2000, CacheReadTokens: 10000, CacheWriteTokens: 400}
}

// invocation is one recorded invocation started at the given instant; reported
// is the model the CLI reported, "" for none (codex and agy report none).
func invocation(started string, reported contract.Key, u contract.Usage) contract.Invocation {
	inv := contract.Invocation{N: 1, Kind: "initial", StartedAt: contract.Timestamp(started), TerminalEvent: !u.Partial, Usage: u}
	if reported != "" {
		inv.ModelReported = &reported
	}
	return inv
}

const (
	inForce        = "2026-12-18T09:00:00Z"
	shippedInForce = "2026-12-21T00:00:00Z"
)

// wantUSD compares an estimate's usd with an exact decimal; "" wants null.
func wantUSD(t *testing.T, got contract.CostEstimate, want string) {
	t.Helper()
	if want == "" {
		if got.USD != nil {
			t.Fatalf("usd = %s, want null", *got.USD)
		}
		return
	}
	if got.USD == nil {
		t.Fatalf("usd = null, want %s (unpriced %v)", want, got.Unpriced)
	}
	g, ok := new(big.Rat).SetString(string(*got.USD))
	if !ok {
		t.Fatalf("usd %q is no decimal", *got.USD)
	}
	w, _ := new(big.Rat).SetString(want)
	if g.Cmp(w) != 0 {
		t.Fatalf("usd = %s, want exactly %s", *got.USD, want)
	}
}

func wantUnpriced(t *testing.T, got contract.CostEstimate, want ...contract.UnpricedModel) {
	t.Helper()
	if got.Unpriced == nil {
		t.Fatal("unpriced is nil; want a list, [] when empty")
	}
	if len(got.Unpriced) != len(want) {
		t.Fatalf("unpriced = %v, want %v", got.Unpriced, want)
	}
	for i := range want {
		if got.Unpriced[i] != want[i] {
			t.Fatalf("unpriced = %v, want %v", got.Unpriced, want)
		}
	}
}

func wantLowerBound(t *testing.T, got contract.CostEstimate, want bool) {
	t.Helper()
	if got.LowerBound != want {
		t.Fatalf("lower_bound = %v, want %v (estimate %+v)", got.LowerBound, want, got)
	}
}

func unresolved(name contract.Key) contract.UnpricedModel {
	return contract.UnpricedModel{Name: name, Reason: contract.UnpricedModelReasonUnresolved}
}

func noPrice(name contract.Key) contract.UnpricedModel {
	return contract.UnpricedModel{Name: name, Reason: contract.UnpricedModelReasonNoPrice}
}
