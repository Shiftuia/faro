package step12_test

import (
	"encoding/json"
	"math/big"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// Every stored invocation holds input 10, output 5, cache read 2 and cache
// write 1 tokens, so one invocation's list price under listCatalog is:
const (
	opusUSD   = "0.00018225" // 10×5 + 5×25 + 2×0.5 + 1×6.25 per Mtok
	codexUSD  = "0.000063"   // 10×2 + 5×8 + 2×0.5 + 1×2
	agyUSD    = "0.0000315"  // 10×1 + 5×4 + 2×0.25 + 1×1
	opusTwice = "0.0003645"  // two Opus invocations
	opusLater = "0.0002187"  // the later Opus price: 10×6 + 5×30 + 2×0.6 + 1×7.5
	usageNow  = "2026-11-28T00:00:00.000000000Z"
	inWindow  = "2026-11-26T01:00:00.000000000Z"
	pastIt    = "2026-11-28T00:00:00.000000000Z"
	sourceURL = "https://example.com/pricing"
)

// unpriced is one expected {name, reason} of an estimate.
type unpriced struct{ name, reason string }

func rate(s string) *contract.PriceRate {
	if s == "" {
		return nil
	}
	r := contract.PriceRate(s)
	return &r
}

// priceRow is one dated price of model; an empty rate is absent.
func priceRow(model, from, input, output, cacheRead, cacheWrite string) contract.CatalogPrice {
	return contract.CatalogPrice{Model: contract.Key(model), EffectiveFrom: from, Source: sourceURL, Note: "list price as checked",
		USDPerMtok: contract.PriceRates{Input: contract.PriceRate(input), Output: contract.PriceRate(output),
			CacheRead: rate(cacheRead), CacheWrite: rate(cacheWrite)}}
}

func catalogOf(t *testing.T, prices ...contract.CatalogPrice) pricing.Catalog {
	t.Helper()
	c, err := pricing.New(contract.ModelCatalog{Models: []contract.CatalogModel{
		{ID: "claude-opus-5-5", Provider: "anthropic", Aliases: []contract.Key{"opus"}},
		{ID: "gpt-5.5", Provider: "openai", Aliases: []contract.Key{"gpt-5.5-codex"}},
		{ID: "gemini-3.0-pro", Provider: "google", Aliases: []contract.Key{"gemini-3-pro"}},
		{ID: "future-model", Provider: "openai"},
		{ID: "pinned-model", Provider: "anthropic"},
	}, Prices: prices})
	must(t, err)
	return c
}

// listCatalog prices Opus, the codex and the agy model from 2026-01-01 and
// future-model only from 2027; pinned-model is known but has no price.
func listCatalog(t *testing.T, more ...contract.CatalogPrice) pricing.Catalog {
	t.Helper()
	return catalogOf(t, append([]contract.CatalogPrice{
		priceRow("claude-opus-5-5", "2026-01-01", "5", "25", "0.5", "6.25"),
		priceRow("gpt-5.5", "2026-01-01", "2", "8", "0.5", "2"),
		priceRow("gemini-3.0-pro", "2026-01-01", "1", "4", "0.25", "1"),
		priceRow("future-model", "2027-01-01", "1", "1", "1", "1"),
	}, more...)...)
}

func withCatalog(c pricing.Catalog) func(*api.ReadDeps) {
	return func(d *api.ReadDeps) { d.Catalog = func() pricing.Catalog { return c } }
}

// sameUSD compares a JSON number with a decimal as exact rationals.
func sameUSD(t *testing.T, got any, expected string) {
	t.Helper()
	n, ok := got.(json.Number)
	if !ok {
		t.Fatalf("usd = %v, want %s", got, expected)
	}
	g, ok1 := new(big.Rat).SetString(string(n))
	w, ok2 := new(big.Rat).SetString(expected)
	if !ok1 || !ok2 || g.Cmp(w) != 0 {
		t.Fatalf("usd = %s, want exactly %s", n, expected)
	}
}

// wantEstimate expects a cost estimate; usd "" means null. unpriced must be a
// list, never null, in the given order.
func wantEstimate(t *testing.T, got any, usd string, lowerBound bool, missing ...unpriced) {
	t.Helper()
	e, ok := got.(object)
	if !ok {
		t.Fatalf("estimate = %v, want an object", got)
	}
	if usd == "" {
		want(t, e["usd"], nil)
	} else {
		sameUSD(t, e["usd"], usd)
	}
	want(t, e["lower_bound"], any(lowerBound))
	l := list(t, e["unpriced"])
	if len(l) != len(missing) {
		t.Fatalf("unpriced = %v, want %v", l, missing)
	}
	for i, m := range missing {
		want(t, l[i].(object)["name"], any(m.name))
		want(t, l[i].(object)["reason"], any(m.reason))
	}
}

// invocationEstimates are a stage run's {n, estimate} in order, checked against ns.
func invocationEstimates(t *testing.T, doc object, ns ...int) []any {
	t.Helper()
	l := list(t, doc["invocation_estimates"])
	want(t, len(l), len(ns))
	for i, n := range ns {
		want(t, integer(t, l[i].(object)["n"]), n)
	}
	return l
}

func estimateOf(item any) any { return item.(object)["estimate"] }

func (f *fixture) addAccount(id string, cli contract.CLI, billing contract.BillingMode) {
	a := f.cfg.Routing.Accounts[0]
	a.ID, a.CLI, a.Billing = contract.Key(id), cli, nil
	if billing != "" {
		a.Billing = &billing
	}
	f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, a)
}

// endedRun seeds task n, running, with one run n*10 ended at ended on the
// given route.
func (f *fixture) endedRun(t *testing.T, n int, ended, cli, model, account string, invs ...invSeed) contract.UUID {
	t.Helper()
	f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: "execute", state: "failed", failure: "transient",
		runningS: 5, ended: ended, cli: cli, model: model, account: account, invs: invs})
	return contract.UUID(id(n * 10))
}

func runPath(run contract.UUID) string { return "/v1/stage-runs/" + string(run) }

// TestCodexAndAgyRunsGetAnEstimateWithoutAReportedCost pins AC-3: a codex and
// an agy run, whose CLIs report no cost and no model, are priced from their
// route's model alias at list price, per invocation and summed per run, while
// usage.cost_usd stays null.
func TestCodexAndAgyRunsGetAnEstimateWithoutAReportedCost(t *testing.T) {
	f := setup(t)
	codex := f.endedRun(t, 10, inWindow, "codex", "gpt-5.5-codex", "primary-account", invSeed{})
	agy := f.endedRun(t, 11, inWindow, "agy", "gemini-3-pro", "primary-account", invSeed{}, invSeed{})
	h := f.reads(at(usageNow), withCatalog(listCatalog(t)))

	doc := read(t, h, runPath(codex), schemaStageRun)
	wantCost(t, doc["usage"].(object)["cost_usd"], "")
	wantEstimate(t, doc["estimate"], codexUSD, false)
	wantEstimate(t, estimateOf(invocationEstimates(t, doc, 1)[0]), codexUSD, false)

	doc = read(t, h, runPath(agy), schemaStageRun)
	wantCost(t, doc["usage"].(object)["cost_usd"], "")
	wantEstimate(t, doc["estimate"], "0.000063", false)
	for _, e := range invocationEstimates(t, doc, 1, 2) {
		wantEstimate(t, estimateOf(e), agyUSD, false)
	}
}

// TestReportedCostAndEstimateStandSideBySide pins AC-2 and AC-3: a Claude run
// that reported its own cost keeps it as recorded in usage.cost_usd, and its
// list-price estimate (the reported canonical name and the route's alias both
// pricing as Opus) stands beside it, never merged, on the stage run, the task's
// timeline row and the task's totals. A run without invocations has neither;
// a task without invocations totals to an unpriced-nothing estimate.
func TestReportedCostAndEstimateStandSideBySide(t *testing.T) {
	f := setup(t)
	task, runs := f.costTask(t, 10, []int{5, 5}, []invSeed{{cost: "0.9", model: "claude-opus-5-5"}}, []invSeed{{cost: "0.1"}})
	write(t, f.db, "UPDATE stage_runs SET resolved_model='opus' WHERE task_id=? AND resolved_cli IS NOT NULL", task)
	f.task(t, f.db, 20, "queued", "", "p2", nil, f.decl.Ref)
	h := f.reads(at(usageNow), withCatalog(listCatalog(t)))

	doc := read(t, h, runPath(runs[0]), schemaStageRun)
	wantCost(t, doc["usage"].(object)["cost_usd"], "0.9")
	want(t, list(t, doc["invocations"])[0].(object)["model_reported"], any("claude-opus-5-5"))
	wantEstimate(t, doc["estimate"], opusUSD, false)

	detail := read(t, h, "/v1/tasks/"+string(task), schemaTask)
	for i, reported := range []string{"0.9", "0.1"} {
		row := find(t, detail["timeline"], "stage_run_id", string(runs[i]))
		wantCost(t, row["usage"].(object)["cost_usd"], reported)
		wantEstimate(t, row["estimate"], opusUSD, false)
	}
	waiting := find(t, detail["timeline"], "stage_run_id", string(runs[2]))
	want(t, waiting["usage"], nil)
	want(t, waiting["estimate"], nil)
	totals := detail["totals"].(object)
	wantCost(t, totals["usage"].(object)["cost_usd"], "1.0")
	wantEstimate(t, totals["estimate"], opusTwice, false)

	empty := read(t, h, "/v1/tasks/"+id(20), schemaTask)
	wantEstimate(t, empty["totals"].(object)["estimate"], "", false)
}

// TestAnUnknownModelIsShownUnpricedNeverGuessed pins AC-2: a name that is no
// catalog id or alias gives usd null and lists the name as recorded with
// `unresolved`; a reported name that does not resolve never falls back to
// the route's model; a known model with no price in force is `no_price`; a
// run mixing a priced and an unpriced invocation is a lower bound listing the
// unpriced name; and without a catalog every name is unresolved.
func TestAnUnknownModelIsShownUnpricedNeverGuessed(t *testing.T) {
	f := setup(t)
	unknownRoute := f.endedRun(t, 10, inWindow, "subscription", "sonnet-ultra", "primary-account", invSeed{})
	unknownReport := f.endedRun(t, 11, inWindow, "subscription", "opus", "primary-account", invSeed{model: "mystery-model"})
	noPrice := f.endedRun(t, 12, inWindow, "codex", "future-model", "primary-account", invSeed{})
	mixed := f.endedRun(t, 13, inWindow, "subscription", "opus", "primary-account",
		invSeed{model: "claude-opus-5-5"}, invSeed{model: "mystery-model"})
	h := f.reads(at(usageNow), withCatalog(listCatalog(t)))

	wantEstimate(t, read(t, h, runPath(unknownRoute), schemaStageRun)["estimate"], "", false, unpriced{"sonnet-ultra", "unresolved"})
	wantEstimate(t, read(t, h, runPath(unknownReport), schemaStageRun)["estimate"], "", false, unpriced{"mystery-model", "unresolved"})
	wantEstimate(t, read(t, h, runPath(noPrice), schemaStageRun)["estimate"], "", false, unpriced{"future-model", "no_price"})

	doc := read(t, h, runPath(mixed), schemaStageRun)
	wantEstimate(t, doc["estimate"], opusUSD, true, unpriced{"mystery-model", "unresolved"})
	parts := invocationEstimates(t, doc, 1, 2)
	wantEstimate(t, estimateOf(parts[0]), opusUSD, false)
	wantEstimate(t, estimateOf(parts[1]), "", false, unpriced{"mystery-model", "unresolved"})

	// No catalog dependency: the empty catalog prices nothing.
	bare := f.reads(at(usageNow))
	wantEstimate(t, read(t, bare, runPath(unknownReport), schemaStageRun)["estimate"], "", false, unpriced{"mystery-model", "unresolved"})
	wantEstimate(t, read(t, bare, runPath(mixed), schemaStageRun)["estimate"], "", false,
		unpriced{"claude-opus-5-5", "unresolved"}, unpriced{"mystery-model", "unresolved"})
	detail := read(t, bare, "/v1/tasks/"+id(10), schemaTask)
	wantEstimate(t, detail["totals"].(object)["estimate"], "", false, unpriced{"sonnet-ultra", "unresolved"})
}

// TestPartialUsageMakesTheEstimateALowerBound pins AC-2: an invocation whose
// usage is partial is priced from its counted tokens as a lower bound, and so
// is every sum it is part of.
func TestPartialUsageMakesTheEstimateALowerBound(t *testing.T) {
	f := setup(t)
	run := f.endedRun(t, 10, inWindow, "subscription", "opus", "primary-account", invSeed{}, invSeed{partial: true})
	h := f.reads(at(usageNow), withCatalog(listCatalog(t)))

	doc := read(t, h, runPath(run), schemaStageRun)
	want(t, doc["usage"].(object)["partial"], any(true))
	wantEstimate(t, doc["estimate"], opusTwice, true)
	parts := invocationEstimates(t, doc, 1, 2)
	wantEstimate(t, estimateOf(parts[0]), opusUSD, false)
	wantEstimate(t, estimateOf(parts[1]), opusUSD, true)

	wantEstimate(t, read(t, h, "/v1/tasks/"+id(10), schemaTask)["totals"].(object)["estimate"], opusTwice, true)
	all := usageRow(t, read(t, h, insightPath("usage", windowFrom, windowTo), schemaInsight))
	wantEstimate(t, all["estimate"], opusTwice, true)
}

// TestAPriceChangeRepricesOnlyInvocationsStartedFromItsDay pins AC-2: with a
// new Opus price from 2026-11-27 (listed before the older row), invocations
// that started before that day's 00:00Z keep the old price and one starting
// at it gets the new one.
func TestAPriceChangeRepricesOnlyInvocationsStartedFromItsDay(t *testing.T) {
	f := setup(t)
	run := f.endedRun(t, 10, pastIt, "subscription", "opus", "primary-account",
		invSeed{}, invSeed{started: "2026-11-26T23:59:59.999999999Z"}, invSeed{started: "2026-11-27T00:00:00.000000000Z"})
	later := priceRow("claude-opus-5-5", "2026-11-27", "6", "30", "0.6", "7.5")
	c := catalogOf(t, later, priceRow("claude-opus-5-5", "2026-01-01", "5", "25", "0.5", "6.25"))
	doc := read(t, f.reads(at(usageNow), withCatalog(c)), runPath(run), schemaStageRun)

	parts := invocationEstimates(t, doc, 1, 2, 3)
	for i, usd := range []string{opusUSD, opusUSD, opusLater} {
		wantEstimate(t, estimateOf(parts[i]), usd, false)
	}
	wantEstimate(t, doc["estimate"], "0.0005832", false)
}

// TestASwappedCatalogRepricesTheStoredInvocation pins AC-2: the estimate is
// derived on each read from the catalog in force, so a catalog replaced
// between two requests reprices the same stored invocation with nothing
// written.
func TestASwappedCatalogRepricesTheStoredInvocation(t *testing.T) {
	f := setup(t)
	run := f.endedRun(t, 10, inWindow, "subscription", "opus", "primary-account", invSeed{})
	current := listCatalog(t)
	h := f.reads(at(usageNow), func(d *api.ReadDeps) { d.Catalog = func() pricing.Catalog { return current } })
	events := total(t, f, "events")

	wantEstimate(t, read(t, h, runPath(run), schemaStageRun)["estimate"], opusUSD, false)
	current = catalogOf(t, priceRow("claude-opus-5-5", "2026-01-01", "6", "30", "0.6", "7.5"))
	wantEstimate(t, read(t, h, runPath(run), schemaStageRun)["estimate"], opusLater, false)
	current = pricing.Catalog{}
	wantEstimate(t, read(t, h, runPath(run), schemaStageRun)["estimate"], "", false, unpriced{"opus", "unresolved"})
	want(t, total(t, f, "events"), events)
}

// usageRow is the one row of a usage insight whose group values are values,
// in order; with no values, the one total row.
func usageRow(t *testing.T, doc object, values ...any) object {
	t.Helper()
	var found []object
	for _, r := range list(t, doc["rows"]) {
		row := r.(object)
		group := list(t, row["group"])
		if len(group) != len(values) {
			continue
		}
		match := true
		for i, v := range values {
			match = match && group[i].(object)["value"] == v
		}
		if match {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d usage rows valued %v, want 1, in %v", len(found), values, doc["rows"])
	}
	return found[0]
}

// wantGroup expects a usage row's counts and sums: runs, invocations,
// reported input tokens and cost ("" null), and its estimate.
func wantGroup(t *testing.T, row object, runs, invocations, input int, cost, usd string, missing ...unpriced) {
	t.Helper()
	want(t, integer(t, row["runs"]), runs)
	want(t, integer(t, row["invocations"]), invocations)
	if invocations == 0 {
		want(t, row["usage"], nil)
		// An estimate over no invocation prices nothing, whether it is null or empty.
		if row["estimate"] != nil {
			wantEstimate(t, row["estimate"], "", false)
		}
		return
	}
	want(t, integer(t, row["usage"].(object)["input_tokens"]), input)
	wantCost(t, row["usage"].(object)["cost_usd"], cost)
	wantEstimate(t, row["estimate"], usd, false, missing...)
}

// billingFixture configures three billed accounts and one without billing:
// in the window run 100 bills subscription (Opus, two invocations reporting
// 0.9 and 0.1), 110 metered (codex), 120 and the invocation-less 130 have no
// billing (agy), 140 is free without invocations and 160 ran on an account
// no longer configured (codex). Run 150 ended after the window.
func billingFixture(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	sub := contract.BillingModeSubscription
	f.cfg.Routing.Accounts[0].Billing = &sub
	f.addAccount("metered-account", "codex", contract.BillingModeMetered)
	f.addAccount("plain-account", "agy", "")
	f.addAccount("free-account", "subscription", contract.BillingModeFree)
	f.endedRun(t, 10, inWindow, "subscription", "opus", "primary-account",
		invSeed{cost: "0.9", model: "claude-opus-5-5"}, invSeed{cost: "0.1"})
	f.endedRun(t, 11, inWindow, "codex", "gpt-5.5-codex", "metered-account", invSeed{})
	f.endedRun(t, 12, inWindow, "agy", "gemini-3-pro", "plain-account", invSeed{})
	f.endedRun(t, 13, inWindow, "agy", "gemini-3-pro", "plain-account")
	f.endedRun(t, 14, inWindow, "subscription", "opus", "free-account")
	f.endedRun(t, 15, pastIt, "codex", "gpt-5.5-codex", "metered-account", invSeed{cost: "9"})
	f.endedRun(t, 16, inWindow, "codex", "gpt-5.5-codex", "gone-account", invSeed{})
	return f
}

func usagePath(groupBy string) string {
	p := insightPath("usage", windowFrom, windowTo)
	if groupBy != "" {
		p += "&group_by=" + groupBy
	}
	return p
}

// TestUsageInsightGroupsByBilling pins AC-3: grouped by the account's billing
// in the configuration in force, each row counts its runs (one without
// invocations included) and invocations and sums the reported usage and the
// estimate exactly; an account without billing, or no longer configured,
// groups under null; a reload's configuration regroups the same runs.
func TestUsageInsightGroupsByBilling(t *testing.T) {
	f := billingFixture(t)
	c := listCatalog(t)
	doc := read(t, f.reads(at(usageNow), withCatalog(c)), usagePath("billing"), schemaInsight)
	want(t, encoded(t, doc["group_by"]), `["billing"]`)
	want(t, len(list(t, doc["rows"])), 4)
	sub := usageRow(t, doc, "subscription")
	want(t, encoded(t, sub["group"]), `[{"dimension":"billing","value":"subscription"}]`)
	wantGroup(t, sub, 1, 2, 20, "1.0", opusTwice)
	wantGroup(t, usageRow(t, doc, "metered"), 1, 1, 10, "", codexUSD)
	wantGroup(t, usageRow(t, doc, "free"), 1, 0, 0, "", "")
	wantGroup(t, usageRow(t, doc, nil), 3, 2, 20, "", "0.0000945")

	reloaded := f.cfg
	reloaded.Routing.Accounts = append([]contract.Account(nil), f.cfg.Routing.Accounts...)
	reloaded.Routing.Accounts[1].Billing = nil
	h := f.reads(at(usageNow), withCatalog(c), func(d *api.ReadDeps) { d.Config = func() contract.Config { return reloaded } })
	doc = read(t, h, usagePath("billing"), schemaInsight)
	want(t, len(list(t, doc["rows"])), 3)
	wantGroup(t, usageRow(t, doc, nil), 4, 3, 30, "", "0.0001575")
}

// TestUsageInsightGroupValuesFollowTheRequestOrder pins AC-3: a row's group
// lists the dimensions in group_by order, whichever order is asked; without
// group_by the insight is one total row with an empty group, and group_by
// echoes as [].
func TestUsageInsightGroupValuesFollowTheRequestOrder(t *testing.T) {
	h := billingFixture(t).reads(at(usageNow), withCatalog(listCatalog(t)))
	doc := read(t, h, usagePath("cli,account"), schemaInsight)
	want(t, encoded(t, doc["group_by"]), `["cli","account"]`)
	want(t, len(list(t, doc["rows"])), 5)
	agy := usageRow(t, doc, "agy", "plain-account")
	want(t, encoded(t, agy["group"]), `[{"dimension":"cli","value":"agy"},{"dimension":"account","value":"plain-account"}]`)
	wantGroup(t, agy, 2, 1, 10, "", agyUSD)
	wantGroup(t, usageRow(t, doc, "codex", "gone-account"), 1, 1, 10, "", codexUSD)

	doc = read(t, h, usagePath("account,cli"), schemaInsight)
	want(t, encoded(t, doc["group_by"]), `["account","cli"]`)
	agy = usageRow(t, doc, "plain-account", "agy")
	want(t, encoded(t, agy["group"]), `[{"dimension":"account","value":"plain-account"},{"dimension":"cli","value":"agy"}]`)

	doc = read(t, h, usagePath(""), schemaInsight)
	want(t, encoded(t, doc["group_by"]), `[]`)
	want(t, len(list(t, doc["rows"])), 1)
	all := usageRow(t, doc)
	want(t, encoded(t, all["group"]), `[]`)
	wantGroup(t, all, 6, 5, 50, "1.0", "0.000522")
}

// TestUsageInsightGroupsByFaroVersionAndModel pins AC-3: faro_version is the
// build each run recorded, null for a run without one; model is the
// canonical id the reported name or the route's alias resolves to, so both
// land in one row, while an unresolved name forms its own row valued as
// recorded and listed unresolved.
func TestUsageInsightGroupsByFaroVersionAndModel(t *testing.T) {
	f := setup(t)
	f.endedRun(t, 10, inWindow, "subscription", "opus", "primary-account", invSeed{})
	f.endedRun(t, 11, inWindow, "subscription", "pinned-model", "primary-account", invSeed{model: "claude-opus-5-5"})
	f.endedRun(t, 12, inWindow, "subscription", "opus", "primary-account", invSeed{model: "mystery-model"})
	f.endedRun(t, 13, inWindow, "subscription", "opus", "primary-account", invSeed{})
	for n, version := range map[int]string{10: "v1.2.0", 11: "v1.2.0", 12: "v1.3.0+dirty"} {
		write(t, f.db, "UPDATE stage_runs SET faro_version=?, faro_commit=? WHERE id=?", version, commitSHA(), id(n*10))
	}
	h := f.reads(at(usageNow), withCatalog(listCatalog(t)))

	doc := read(t, h, usagePath("faro_version"), schemaInsight)
	want(t, len(list(t, doc["rows"])), 3)
	wantGroup(t, usageRow(t, doc, "v1.2.0"), 2, 2, 20, "", opusTwice)
	wantGroup(t, usageRow(t, doc, "v1.3.0+dirty"), 1, 1, 10, "", "", unpriced{"mystery-model", "unresolved"})
	wantGroup(t, usageRow(t, doc, nil), 1, 1, 10, "", opusUSD)

	doc = read(t, h, usagePath("model"), schemaInsight)
	want(t, len(list(t, doc["rows"])), 2)
	wantGroup(t, usageRow(t, doc, "claude-opus-5-5"), 3, 3, 30, "", "0.00054675")
	wantGroup(t, usageRow(t, doc, "mystery-model"), 1, 1, 10, "", "", unpriced{"mystery-model", "unresolved"})
}

// TestUsageInsightRefusesABadGroupBy pins AC-3: an unknown or repeated
// dimension, an empty element or value, a repeated parameter, and group_by on
// another insight are refused as schema_invalid.
// INV-3
func TestUsageInsightRefusesABadGroupBy(t *testing.T) {
	h := billingFixture(t).reads(at(usageNow), withCatalog(listCatalog(t)))
	for _, path := range []string{
		usagePath("bogus"), usagePath("billing,bogus"), usagePath("billing,billing"), usagePath("billing,"),
		usagePath(",billing"), usagePath("billing,,model"), insightPath("usage", windowFrom, windowTo) + "&group_by=",
		usagePath("billing") + "&group_by=model", usagePath("Billing"), usagePath("billing%20"),
		insightPath("time", windowFrom, windowTo) + "&group_by=billing",
		insightPath("models", windowFrom, windowTo) + "&group_by=model",
	} {
		t.Run(path, func(t *testing.T) {
			refuse(t, h, path, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
		})
	}
	read(t, h, usagePath("work_type,stage,model,cli,account,billing,repo,tier,faro_version,outcome,run_state"), schemaInsight)
}

// costFigures are the task header's visible text on its page.
func costFigures(t *testing.T, f *fixture, c pricing.Catalog, task string) string {
	t.Helper()
	body := page(t, f.screen(at(usageNow), withCatalog(c)), "/ui/tasks/"+task, http.StatusOK)
	return visible(byID(t, byID(t, body, "live"), "task"))
}

// TestUITaskHeaderShowsReportedCostBesideTheEstimate pins AC-3's task page:
// the header labels the CLI-reported cost and the list-price estimate apart,
// a lower-bound estimate reads ">=" before its amount, and an unpriced model
// shows its name and why.
func TestUITaskHeaderShowsReportedCostBesideTheEstimate(t *testing.T) {
	f := setup(t)
	// 100000 USD per Mtok of input and output: one invocation is exactly $1.50.
	c := catalogOf(t, priceRow("pinned-model", "2026-01-01", "100000", "100000", "0", "0"))
	exact, _ := f.costTask(t, 10, []int{5}, []invSeed{{cost: "0.25"}})
	bound, _ := f.costTask(t, 11, []int{5}, []invSeed{{cost: "0.25"}, {cost: "0.5", partial: true}})
	unknown, _ := f.costTask(t, 12, []int{5}, []invSeed{{cost: "0.25", model: "mystery-model"}})
	noPrice, _ := f.costTask(t, 13, []int{5}, []invSeed{{cost: "0.25"}})
	write(t, f.db, "UPDATE stage_runs SET resolved_model='future-model' WHERE task_id=? AND resolved_cli IS NOT NULL", noPrice)

	text := costFigures(t, f, c, string(exact))
	shows(t, text, "Reported by CLI", "$0.25", "Estimate (list price)", "$1.50")
	hides(t, text, ">=")

	text = costFigures(t, f, c, string(bound))
	shows(t, text, "Reported by CLI", "Estimate (list price)")
	if !strings.Contains(text, ">=$3.00") && !strings.Contains(text, ">= $3.00") {
		t.Errorf("the lower-bound estimate $3.00 has no >= prefix: %q", text)
	}

	text = costFigures(t, f, c, string(unknown))
	shows(t, text, "Reported by CLI", "$0.25", "Estimate (list price)", "mystery-model", "unresolved")
	hides(t, text, "$1.50")

	shows(t, costFigures(t, f, listCatalog(t), string(noPrice)), "Estimate (list price)", "future-model", "no_price")
}

// TestShippedCatalogAttributesAndPricesClaude56AndHistorical55Runs pins AC-1 (task 80876): with the shipped
// config/models.toml, stage runs reporting claude-opus-5-6 or claude-sonnet-5-6 (ModelReported) and alias-routed
// runs on 2026-12-21 are attributed to 5.6 and priced at 5.6 rates, while historical runs reporting 5.5 stay
// attributed to 5.5 and priced.
func TestShippedCatalogAttributesAndPricesClaude56AndHistorical55Runs(t *testing.T) {
	f := setup(t)
	c, err := config.LoadModelCatalog(filepath.Join(shipped.Root(t), "config", "models.toml"))
	must(t, err)
	const (
		dec18     = "2026-12-18T12:00:00.000000000Z"
		dec21     = "2026-12-21T12:00:00.000000000Z"
		dec22     = "2026-12-22T00:00:00.000000000Z"
		opusOne   = "0.0001454" // 10×4 + 5×20 + 2×0.2 + 1×5 per Mtok
		opusTwo   = "0.0002908"
		sonnetOne = "0.0000727" // 10×2 + 5×10 + 2×0.1 + 1×2.5 per Mtok
		sonnetTwo = "0.0001454"
	)
	opusReported := f.endedRun(t, 10, dec21, "subscription", "opus", "primary-account", invSeed{model: "claude-opus-5-6", started: dec21})
	f.endedRun(t, 11, dec21, "subscription", "opus", "primary-account", invSeed{started: dec21})
	sonnetReported := f.endedRun(t, 12, dec21, "subscription", "sonnet", "primary-account", invSeed{model: "claude-sonnet-5-6", started: dec21})
	f.endedRun(t, 13, dec21, "subscription", "sonnet", "primary-account", invSeed{started: dec21})
	opus55 := f.endedRun(t, 14, dec18, "subscription", "opus", "primary-account", invSeed{model: "claude-opus-5-5", started: dec18})
	f.endedRun(t, 15, dec18, "subscription", "sonnet", "primary-account", invSeed{model: "claude-sonnet-5-5", started: dec18})

	h := f.reads(at(dec22), withCatalog(c))
	for _, tc := range []struct {
		run        contract.UUID
		model, usd string
	}{
		{opusReported, "claude-opus-5-6", opusOne},
		{sonnetReported, "claude-sonnet-5-6", sonnetOne},
		{opus55, "claude-opus-5-5", opusOne},
	} {
		doc := read(t, h, runPath(tc.run), schemaStageRun)
		want(t, list(t, doc["invocations"])[0].(object)["model_reported"], any(tc.model))
		wantEstimate(t, doc["estimate"], tc.usd, false)
	}

	doc := read(t, h, insightPath("usage", "2026-12-18T00:00:00Z", "2026-12-22T00:00:00Z")+"&group_by=model", schemaInsight)
	want(t, len(list(t, doc["rows"])), 4)
	wantGroup(t, usageRow(t, doc, "claude-opus-5-6"), 2, 2, 20, "", opusTwo)
	wantGroup(t, usageRow(t, doc, "claude-sonnet-5-6"), 2, 2, 20, "", sonnetTwo)
	wantGroup(t, usageRow(t, doc, "claude-opus-5-5"), 1, 1, 10, "", opusOne)
	wantGroup(t, usageRow(t, doc, "claude-sonnet-5-5"), 1, 1, 10, "", sonnetOne)
}
