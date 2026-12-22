# Model price catalog and derived cost estimates (task 71060)

Run `go test -count=1 ./acceptance/usage`. Pure tables over the core pricing package, the catalog reader and the
shipped catalog config/models.toml; no network, no clock, no database. The read API, UI and CLI cases are in
`acceptance/step12` (`usage_test.go`), start and SIGHUP in `acceptance/daemon` (`catalog_test.go`), the
recorded build in `acceptance/step9` (`build_test.go`).

## Required API (the tests compile against exactly these)
```go
package pricing // github.com/Shiftuia/faro/core/pricing, pure
type Catalog struct{ /* unexported */ } // the zero value is the empty catalog
func New(c contract.ModelCatalog) (Catalog, error)
func (c Catalog) Resolve(name contract.Key) (id contract.Key, ok bool)
func (c Catalog) Estimate(routeModel contract.Key, inv contract.Invocation) contract.CostEstimate
func Sum(parts ...contract.CostEstimate) contract.CostEstimate

package config
func LoadModelCatalog(path string) (pricing.Catalog, error) // TOML, strict decode, pricing.New

package api   // ReadDeps.Catalog func() pricing.Catalog: the catalog in force per request; nil is the empty one
package worker // Dependencies.Build contract.FaroBuild replaces Revision; the manifest's faro_revision is Build.Commit
```
`stage_runs` gains nullable `faro_version` and `faro_commit` (migration 0019); step12's fixtures write them.

## Choices and defaults
- The catalog reaches reads through `ReadDeps.Catalog`, like `ReadDeps.Config`, instead of new `ApplyConfig` and
  `Reload` parameters: every existing caller stays as it is, and the estimate is a read-time derivation.
- `estimate`, `invocation_estimates` and `faro_build` on `stage-run.v1` are optional-nullable, not required:
  the worker decodes stored run manifests (`worker/startup.go`) and an older manifest must still decode.
- An estimate's `usd` is compared as an exact rational, never as text: `"0.0000003"` and `"3E-7"` are equal.
- Name: `model_reported`, else the route model; a reported name that does not resolve never falls back.
- The price in force is the model's row with the greatest `effective_from` at or before the invocation's
  `started_at` (a UTC date, from 00:00Z).
- `reasoning_tokens` is part of `output_tokens`; it is priced apart only when the row has a `reasoning` rate.
- `lower_bound`: partial usage, or a class with tokens and no rate; a sum also when a part is unpriced while
  `usd` is set. `unpriced` is distinct and sorted by name, then reason, and `[]` (never null) when empty.

| Criterion | Test | Pinned behaviour |
|---|---|---|
| AC-2a | TestAnAliasAndTheReportedNameResolveToOneModel, TestAnUnresolvedReportedNameIsShownNeverGuessed | `opus` and `claude-opus-5-5` give one id and one price; an unknown reported name gives `usd` null and `{name, unresolved}` even when the route resolves. |
| AC-2b | TestCatalogRefusesABadRowNamingIt | duplicate id or alias, unknown model, duplicate `(model, effective_from)`, a bad date, rate, `source` or empty `note` refuse the catalog with an error naming the row's model and date or id. |
| AC-2c | TestAPriceChangeOnDayDRepricesOnlyFromD, TestNoPriceInForceGivesNull, TestPartialUsageGivesALowerBound | price in force by `started_at`; before the first row `no_price`; partial usage or a class without a rate gives `lower_bound`. |
| AC-2c | TestEstimateIsExact, TestReasoningIsPricedApartOnlyWhenTheRowSaysSo | 1 token at `"0.3"` is exactly `0.0000003`; the reasoning split. |
| AC-2c | TestSumMarksALowerBoundAndListsUnpriced | a mixed sum is a lower bound listing each unpriced name once; nothing priced is `usd` null. |
| AC-3 | TestACodexInvocationWithoutReportedCostGetsAnEstimate | a CLI reporting no cost or model is priced through its route alias; `cost_usd` stays null. |
| AC-2b | TestLoadModelCatalogReadsTOMLStrictly | `config.LoadModelCatalog` reads the TOML; a float rate, an unknown key, a bad row, a missing member or bad TOML refuse it, named. |
| AC-2b, AC-3 | TestTheShippedCatalogLoadsAndPricesEveryShippedRoute | the shipped config/models.toml loads; each model and alias resolves to its id; a model with a price row has one in force on 2026-12-21 (a subscription-only model has none); every row has an https source and a note; `opus` and `claude-opus-5-6` are one model; `anthropic`, `openai` (codex) and `google` (agy) models are priced. Which names the host's routes and recorded runs use is review's check against `faro insights models`. |

## Live routes in the catalog (task 77980)

`testdata/live-routing.toml` copies the deploy template's routing table (automation's `faro.toml.j2` and defaults);
update it with the template. A free model is a price row with zero input and output rates, no new catalog key.

| Criterion | Test | Pinned behaviour |
|---|---|---|
| AC-1 | TestEveryModelAShippedRoutingTableNamesResolvesInTheCatalog | every candidate model of `acceptance/deploy/testdata/full.toml` and `testdata/live-routing.toml` resolves in config/models.toml; none reads `unresolved`. |
| AC-1 | TestTheCatalogOffersEveryLiveRoutedModel | `gpt-6.3-astra`, `gpt-6.2-astra` (family `gpt`), `gemini-4-neon-high` (`gemini`) and `claude-sonnet-5-5` (`claude`) are offered by id with a label. |
| AC-1 | TestTheOpencodeFreeModelsAreOfferedByVendorAndCostNothing | the three `opencode/*-free` models are offered with a label, each under its own vendor family (never `opencode`), and cost exactly 0 with nothing unpriced. |
| AC-1 (80876) | TestShippedCatalogAddsClaude56MovesAliasesAndKeeps55History | `claude-opus-5-6` and `claude-sonnet-5-6` exist under `anthropic`/`claude` with labels and own `opus`/`sonnet`; 5.5 models remain without aliases. |
| AC-1 (80876) | TestShippedCatalogPricesClaude56AndHistorical55Runs | 5.6 models carry `[[prices]]` rows citing Anthropic's pricing page in force on `2026-12-21` ($4/$20/$0.20/$5 Opus, $2/$10/$0.10/$2.50 Sonnet); 5.5 history stays priced. |
