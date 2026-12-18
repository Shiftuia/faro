package engine

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/store"
)

// UsageDimensions is every dimension the usage insight groups by: the usage_dimension enum, in its order.
var UsageDimensions = []contract.UsageDimension{
	contract.UsageDimensionWorkType, contract.UsageDimensionStage, contract.UsageDimensionModel, contract.UsageDimensionCLI,
	contract.UsageDimensionAccount, contract.UsageDimensionBilling, contract.UsageDimensionRepo, contract.UsageDimensionTier,
	contract.UsageDimensionFaroVersion, contract.UsageDimensionOutcome, contract.UsageDimensionRunState,
}

// usageGroup is the invocations and runs of one distinct value of the group_by dimensions.
type usageGroup struct {
	values    []*string
	runs      map[string]bool
	sum       usageSum
	estimates []contract.CostEstimate
}

// usageRows groups the runs that ended in the window by the given dimensions. Each invocation is one row of the
// query, a run without any one row of its own, so a run is counted wherever one of its rows lands. The reported
// usage is summed as recorded and the estimate is derived here from the same tokens and the catalog in force; the
// two are never merged.
func usageRows(
	ctx context.Context, q *store.Queries, from, to contract.Timestamp, by []contract.UsageDimension,
	cfg contract.Config, catalog pricing.Catalog,
) ([]contract.InsightRow, error) {
	rows, err := q.InsightUsage(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	var groups []*usageGroup
	index := map[string]*usageGroup{}
	for _, r := range rows {
		routeModel := contract.Key(r.ResolvedModel.String)
		var inv contract.Invocation
		model := r.ResolvedModel
		if r.InvocationN.Valid {
			inv = contract.Invocation{
				N: int(r.InvocationN.Int64), StartedAt: contract.Timestamp(r.InvocationStartedAt.String),
				ModelReported: optional[contract.Key](r.ModelReported), Usage: invocationUsage(r),
			}
			model = sql.NullString{String: string(pricing.ModelName(routeModel, inv)), Valid: true}
		}
		values := make([]*string, len(by))
		for i, d := range by {
			values[i] = usageValue(d, r, model, cfg, catalog)
		}
		key := groupKey(values)
		g := index[key]
		if g == nil {
			g = &usageGroup{values: values, runs: map[string]bool{}}
			index[key], groups = g, append(groups, g)
		}
		g.runs[r.StageRunID] = true
		if !r.InvocationN.Valid {
			continue
		}
		if err := g.sum.add(inv.Usage); err != nil {
			return nil, err
		}
		g.estimates = append(g.estimates, catalog.Estimate(routeModel, inv))
	}
	slices.SortFunc(groups, func(a, b *usageGroup) int { return compareValues(a.values, b.values) })
	out := []contract.InsightRow{}
	for _, g := range groups {
		estimate := pricing.Sum(g.estimates...)
		invocations := g.sum.counted
		row := contract.InsightRow{Runs: len(g.runs), Invocations: &invocations, Estimate: &estimate, Group: make([]contract.InsightRowGroupElem, len(by))}
		for i, d := range by {
			row.Group[i] = contract.InsightRowGroupElem{Dimension: d, Value: g.values[i]}
		}
		if g.sum.counted > 0 {
			usage, err := g.sum.usage()
			if err != nil {
				return nil, err
			}
			row.Usage = &usage
		}
		out = append(out, row)
	}
	return out, nil
}

func invocationUsage(r store.InsightUsageRow) contract.Usage {
	return contract.Usage{
		InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens),
		CacheReadTokens: int(r.CacheReadTokens), CacheWriteTokens: int(r.CacheWriteTokens),
		ReasoningTokens: optionalInt[int](r.ReasoningTokens), CostUSD: optional[contract.Decimal](r.CostUsd),
		Partial: r.UsagePartial == 1,
	}
}

// usageValue is a row's value of one dimension; nil when the run or task has none. A model is the canonical id its
// name resolves to, else the name as recorded, whose estimate then lists it unresolved. Billing is the mode of the
// account in the configuration in force: nil when it sets none or the account is no longer configured.
func usageValue(
	d contract.UsageDimension, r store.InsightUsageRow, model sql.NullString, cfg contract.Config, catalog pricing.Catalog,
) *string {
	text := func(v sql.NullString) *string {
		if !v.Valid {
			return nil
		}
		return &v.String
	}
	str := func(v string) *string { return &v }
	switch d {
	case contract.UsageDimensionWorkType:
		return str(r.WorkType)
	case contract.UsageDimensionStage:
		return str(r.Stage)
	case contract.UsageDimensionRunState:
		return str(r.RunState)
	case contract.UsageDimensionTier:
		return str(r.Tier)
	case contract.UsageDimensionCLI:
		return text(r.ResolvedCli)
	case contract.UsageDimensionAccount:
		return text(r.AccountID)
	case contract.UsageDimensionRepo:
		return text(r.PrimaryRepo)
	case contract.UsageDimensionFaroVersion:
		return text(r.FaroVersion)
	case contract.UsageDimensionOutcome:
		return text(r.OutcomeCode)
	case contract.UsageDimensionModel:
		if !model.Valid {
			return nil
		}
		if id, ok := catalog.Resolve(contract.Key(model.String)); ok {
			return str(string(id))
		}
		return &model.String
	case contract.UsageDimensionBilling:
		i := slices.IndexFunc(cfg.Routing.Accounts, func(a contract.Account) bool { return string(a.ID) == r.AccountID.String })
		if !r.AccountID.Valid || i < 0 || cfg.Routing.Accounts[i].Billing == nil {
			return nil
		}
		return str(string(*cfg.Routing.Accounts[i].Billing))
	}
	panic(fmt.Sprintf("engine: unknown usage dimension %q", d))
}

// groupKey tells apart nil from the empty string and every value from the next.
func groupKey(values []*string) string {
	var b strings.Builder
	for _, v := range values {
		if v == nil {
			b.WriteString("n;")
			continue
		}
		fmt.Fprintf(&b, "v%d:%s;", len(*v), *v)
	}
	return b.String()
}

// compareValues orders groups by their values, a null last.
func compareValues(a, b []*string) int {
	for i := range a {
		switch {
		case a[i] == nil && b[i] == nil:
		case a[i] == nil:
			return 1
		case b[i] == nil:
			return -1
		default:
			if c := cmp.Compare(*a[i], *b[i]); c != 0 {
				return c
			}
		}
	}
	return 0
}
