package engine

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// InsightQuery is a closed window of instants and the insight to compute in it.
type InsightQuery struct {
	Name     contract.InsightName
	From, To time.Time
}

// Insight computes one saved query over the runs that ended and the decisions
// recorded inside the window, from a single snapshot. The window is compared as
// instants, and stored times always have nine fraction digits.
func Insight(ctx context.Context, db *sql.DB, query InsightQuery) (contract.Insight, error) {
	out := contract.Insight{
		Schema: "faro.api.v1.insight", Name: query.Name,
		From: contract.Timestamp(query.From.UTC().Format(canonicalUTCLayout)),
		To:   contract.Timestamp(query.To.UTC().Format(canonicalUTCLayout)),
		Rows: []contract.InsightRow{},
	}
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		q := store.New(tx)
		var err error
		switch query.Name {
		case contract.InsightNameCost:
			out.Rows, err = costRows(ctx, q, out.From, out.To)
		case contract.InsightNameModels:
			out.Rows, err = modelRows(ctx, q, out.From, out.To)
		case contract.InsightNameTime:
			out.Rows, err = timeRows(ctx, q, out.From, out.To)
		case contract.InsightNameFailureRate:
			out.Rows, err = failureRows(ctx, q, out.From, out.To)
		default:
			err = fmt.Errorf("unknown insight %s", query.Name)
		}
		return err
	})
	if err != nil {
		return contract.Insight{}, fmt.Errorf("engine: insight %s: %w", query.Name, err)
	}
	return out, nil
}

func costRows(ctx context.Context, q *store.Queries, from, to contract.Timestamp) ([]contract.InsightRow, error) {
	rows, err := q.InsightCost(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	type group struct {
		workType, stage string
		runs            map[string]bool
		sum             usageSum
	}
	var groups []*group
	for _, r := range rows {
		var g *group
		if n := len(groups); n > 0 && groups[n-1].workType == r.WorkType && groups[n-1].stage == r.Stage {
			g = groups[n-1]
		} else {
			g = &group{workType: r.WorkType, stage: r.Stage, runs: map[string]bool{}}
			groups = append(groups, g)
		}
		g.runs[r.StageRunID] = true
		if !r.InvocationN.Valid {
			continue
		}
		usage := contract.Usage{
			InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens),
			CacheReadTokens: int(r.CacheReadTokens), CacheWriteTokens: int(r.CacheWriteTokens),
			ReasoningTokens: optionalInt[int](r.ReasoningTokens), CostUSD: optional[contract.Decimal](r.CostUsd),
			Partial: r.UsagePartial == 1,
		}
		if err := g.sum.add(usage); err != nil {
			return nil, err
		}
	}
	out := []contract.InsightRow{}
	for _, g := range groups {
		work, stage := contract.Key(g.workType), contract.Key(g.stage)
		row := contract.InsightRow{WorkType: &work, Stage: &stage, Runs: len(g.runs)}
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

// modelRows groups the agent runs that ended in the window by resolved model, stage and the task's tier.
// A run counts once however many invocations it has. first_pass and landed are read now, so a task still
// open may flip a run's first_pass when it runs a later attempt.
func modelRows(ctx context.Context, q *store.Queries, from, to contract.Timestamp) ([]contract.InsightRow, error) {
	rows, err := q.InsightModels(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	type key struct{ model, stage, tier string }
	type group struct {
		key                                      key
		runs                                     map[string]bool
		running                                  []int
		firstAttempts, firstPass, landed, rounds int
		sum                                      usageSum
	}
	groups := map[key]*group{}
	var order []*group
	for _, r := range rows {
		k := key{r.Model, r.Stage, r.Tier}
		g := groups[k]
		if g == nil {
			g = &group{key: k, runs: map[string]bool{}}
			groups[k], order = g, append(order, g)
		}
		if !g.runs[r.StageRunID] {
			g.runs[r.StageRunID] = true
			g.running = append(g.running, int(r.RunningS))
			succeeded := r.RunState == string(contract.StageRunStateSucceeded)
			if r.Attempt == 1 {
				g.firstAttempts++
				if succeeded && !r.LaterAttempt {
					g.firstPass++
				}
			}
			if succeeded && !r.LaterAttempt && r.TaskState == string(contract.TaskStateDone) {
				g.landed++
				g.rounds += int(r.Attempt)
			}
		}
		if !r.InvocationN.Valid {
			continue
		}
		usage := contract.Usage{
			InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens),
			CacheReadTokens: int(r.CacheReadTokens), CacheWriteTokens: int(r.CacheWriteTokens),
			ReasoningTokens: optionalInt[int](r.ReasoningTokens), CostUSD: optional[contract.Decimal](r.CostUsd),
			Partial: r.UsagePartial == 1,
		}
		if err := g.sum.add(usage); err != nil {
			return nil, err
		}
	}
	out := []contract.InsightRow{}
	for _, g := range order {
		model, stage, tier := contract.Key(g.key.model), contract.Key(g.key.stage), contract.Tier(g.key.tier)
		slices.Sort(g.running)
		p50, p90 := nearestRank(g.running, 50), nearestRank(g.running, 90)
		row := contract.InsightRow{
			Model: &model, Stage: &stage, Tier: &tier, Runs: len(g.runs), RunningSP50: &p50, RunningSP90: &p90,
			FirstAttempts: &g.firstAttempts, FirstPass: &g.firstPass, Landed: &g.landed, RoundsToLand: &g.rounds,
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

func timeRows(ctx context.Context, q *store.Queries, from, to contract.Timestamp) ([]contract.InsightRow, error) {
	runs, err := q.InsightRunTimes(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	waits, err := q.InsightWaits(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	type key struct{ workType, stage string }
	type group struct {
		running []int
		broker  *int
		waited  *int
		split   contract.WaitSplit
	}
	groups := map[key]*group{}
	var order []key
	at := func(k key) *group {
		if groups[k] == nil {
			groups[k] = &group{}
			order = append(order, k)
		}
		return groups[k]
	}
	for _, r := range runs {
		g := at(key{r.WorkType, r.Stage})
		g.running = append(g.running, int(r.RunningS))
		// An unsettled wait may still change, so only a settled one is counted.
		if r.BrokerSettled == 1 && r.BrokerWaitedMs.Valid {
			sum := int(r.BrokerWaitedMs.Int64)
			if g.broker != nil {
				sum += *g.broker
			}
			g.broker = &sum
		}
	}
	for _, r := range waits {
		stage := r.RunStage.String
		if claim, ok := r.ClaimStage.(string); ok && !r.RunStage.Valid {
			stage = claim
		}
		g := at(key{r.WorkType, stage})
		total := int(r.WaitedS)
		if g.waited != nil {
			total += *g.waited
		}
		g.waited = &total
		g.split.PausedS += int(r.PausedS)
		g.split.RetryBackoffS += int(r.RetryBackoffS)
		g.split.ContentionS += int(r.ContentionS)
	}
	slices.SortFunc(order, func(a, b key) int {
		if a.workType != b.workType {
			return compareStrings(a.workType, b.workType)
		}
		return compareStrings(a.stage, b.stage)
	})
	out := []contract.InsightRow{}
	for _, k := range order {
		g := groups[k]
		work, stage := contract.Key(k.workType), contract.Key(k.stage)
		row := contract.InsightRow{WorkType: &work, Stage: &stage, Runs: len(g.running)}
		if len(g.running) > 0 {
			slices.Sort(g.running)
			p50, p90 := nearestRank(g.running, 50), nearestRank(g.running, 90)
			row.RunningSP50, row.RunningSP90 = &p50, &p90
		}
		row.BrokerWaitedMs = g.broker
		if g.waited != nil {
			row.WaitedS = g.waited
			split := g.split
			row.Wait = &split
		}
		out = append(out, row)
	}
	return out, nil
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// nearestRank is the ceil(p/100*n)-th smallest of sorted values.
func nearestRank(sorted []int, percent int) int {
	rank := (percent*len(sorted) + 99) / 100
	return sorted[max(rank, 1)-1]
}

func failureRows(ctx context.Context, q *store.Queries, from, to contract.Timestamp) ([]contract.InsightRow, error) {
	rows, err := q.InsightFailureRate(ctx, string(from), string(to))
	if err != nil {
		return nil, err
	}
	out := []contract.InsightRow{}
	for _, r := range rows {
		stage := contract.Key(r.StageKind)
		out = append(out, contract.InsightRow{
			Stage: &stage, FailureClass: optional[contract.FailureClass](r.FailureClass),
			Runs: int(r.Runs), Failed: int(r.Failed),
		})
	}
	return out, nil
}
