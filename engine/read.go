package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

// maxCostBytes is the longest number literal a faro message carries.
const maxCostBytes = 32

// TaskDetail reads one task with its runs, gates, live waits, timeline and
// totals from a single snapshot, evaluated at now. It reports false for a task
// that does not exist.
func TaskDetail(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	taskID contract.UUID,
) (contract.TaskDetail, bool, error) {
	var detail contract.TaskDetail
	found := false
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := (&Engine{cfg: cfg}).writer(tx)
		agg, err := w.loadTask(ctx, string(taskID))
		if err != nil || agg.state.Task == nil {
			return err
		}
		found = true
		detail, err = w.taskDetail(ctx, agg, now)
		return err
	})
	if err != nil {
		return contract.TaskDetail{}, false, fmt.Errorf("engine: task %s: %w", taskID, err)
	}
	return detail, found, nil
}

// StageRun reads the read model of one run from a single snapshot.
func (e *Engine) StageRun(ctx context.Context, runID contract.UUID) (contract.StageRunRecord, error) {
	var found contract.StageRunRecord
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		w := e.writer(tx)
		row, err := w.q.BrokerRun(ctx, string(runID))
		if err != nil {
			return err
		}
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		for _, run := range agg.state.Runs {
			if run.Record.ID == runID {
				found, err = withUsage(run.Record)
				return err
			}
		}
		return errors.New("engine: the run is not of its task")
	})
	if err != nil {
		return contract.StageRunRecord{}, fmt.Errorf("engine: stage run %s: %w", runID, err)
	}
	return found, nil
}

// withUsage fills a run's derived usage, null while it has no invocation.
func withUsage(rec contract.StageRunRecord) (contract.StageRunRecord, error) {
	if len(rec.Invocations) == 0 {
		return rec, nil
	}
	var sum usageSum
	for _, inv := range rec.Invocations {
		if err := sum.add(inv.Usage); err != nil {
			return rec, err
		}
	}
	usage, err := sum.usage()
	if err != nil {
		return rec, err
	}
	rec.Usage = &usage
	return rec, nil
}

func (w *writer) taskDetail(ctx context.Context, agg aggregate, now contract.Timestamp) (contract.TaskDetail, error) {
	record := agg.state.Task.Record
	out := contract.TaskDetail{
		Schema:    "faro.api.v1.task_detail",
		StageRuns: []contract.StageRunRecord{},
		Gates:     append([]contract.GateRecord{}, agg.state.Gates...),
		Waits:     []contract.Wait{},
		Timeline:  []contract.TimelineRow{},
	}
	waited, rows, err := w.waitFacts(ctx, record.ID)
	if err != nil {
		return out, err
	}
	var total usageSum
	for _, run := range agg.state.Runs {
		rec, err := withUsage(run.Record)
		if err != nil {
			return out, err
		}
		for _, inv := range rec.Invocations {
			if err := total.add(inv.Usage); err != nil {
				return out, err
			}
		}
		out.StageRuns = append(out.StageRuns, rec)
		admitted := rows[rec.ID]
		out.Timeline = append(out.Timeline, contract.TimelineRow{
			Stage: rec.Stage, StageRunID: rec.ID, Attempt: rec.Attempt, State: rec.State,
			CreatedAt: rec.CreatedAt, StartedAt: rec.StartedAt, EndedAt: rec.EndedAt,
			WaitedS: admitted.waitedS, Wait: admitted.wait, RunningS: rec.RunningS,
			RoutingKey: rec.RoutingKey, FailureClass: rec.FailureClass, Usage: rec.Usage,
		})
		out.Totals.RunningS += rec.RunningS
	}
	out.Totals.WaitedS = waited
	if out.Totals.Usage, err = total.usage(); err != nil {
		return out, err
	}

	if record.State == contract.TaskStateQueued {
		record.EffectivePriorityClass, err = queue.EffectivePriority(record.Spec.PriorityClass,
			contract.Timestamp(agg.enqueuedAt), now, w.e.cfg.Limits.AgingS)
		if err != nil {
			return out, err
		}
	}
	out.Task = record

	snapshot, err := w.snapshot(ctx, now)
	if err != nil {
		return out, err
	}
	_, waits, err := queue.Evaluate(snapshot)
	if err != nil {
		return out, err
	}
	out.Waits = append(out.Waits, waits[record.ID]...)
	for _, run := range agg.state.Runs {
		out.Waits = append(out.Waits, waits[run.Record.ID]...)
	}
	return out, nil
}

type admission struct {
	waitedS int
	wait    *contract.WaitSplit
}

// waitFacts sums what the claim and admit decisions of a task recorded, and keeps
// each run's own admission.
func (w *writer) waitFacts(
	ctx context.Context,
	taskID contract.UUID,
) (int, map[contract.UUID]admission, error) {
	events, err := w.q.TaskTimelineEvents(ctx, nullable(&taskID))
	if err != nil {
		return 0, nil, fmt.Errorf("engine: timeline: %w", err)
	}
	total := 0
	runs := map[contract.UUID]admission{}
	for _, event := range events {
		kind := contract.EventKind(event.Kind)
		if kind != contract.EventKindTaskClaimed && kind != contract.EventKindStageRunAdmitted {
			continue
		}
		var decision struct {
			WaitedS int                `json:"waited_s"`
			Wait    contract.WaitSplit `json:"wait"`
		}
		if err := json.Unmarshal([]byte(event.PayloadJson), &decision); err != nil {
			return 0, nil, fmt.Errorf("engine: timeline event %d: %w", event.Seq, err)
		}
		total += decision.WaitedS
		if kind == contract.EventKindStageRunAdmitted {
			if !event.StageRunID.Valid {
				return 0, nil, errors.New("engine: an admission names no run")
			}
			runs[contract.UUID(event.StageRunID.String)] = admission{waitedS: decision.WaitedS, wait: &decision.Wait}
		}
	}
	return total, runs, nil
}

// usageSum adds invocation usage exactly. Cost and reasoning tokens stay null
// when no invocation reported them.
type usageSum struct {
	total contract.Usage
	// cost is the sum scaled by ten to the power of scale.
	cost  *big.Int
	scale int
}

func (s *usageSum) add(u contract.Usage) error {
	s.total.InputTokens += u.InputTokens
	s.total.OutputTokens += u.OutputTokens
	s.total.CacheReadTokens += u.CacheReadTokens
	s.total.CacheWriteTokens += u.CacheWriteTokens
	s.total.Partial = s.total.Partial || u.Partial
	if u.ReasoningTokens != nil {
		sum := *u.ReasoningTokens
		if s.total.ReasoningTokens != nil {
			sum += *s.total.ReasoningTokens
		}
		s.total.ReasoningTokens = &sum
	}
	if u.CostUSD == nil {
		return nil
	}
	value, scale, err := parseDecimal(string(*u.CostUSD))
	if err != nil {
		return err
	}
	if s.cost == nil {
		s.cost, s.scale = value, scale
		return nil
	}
	for s.scale < scale {
		s.cost.Mul(s.cost, big.NewInt(10))
		s.scale++
	}
	for scale < s.scale {
		value.Mul(value, big.NewInt(10))
		scale++
	}
	s.cost.Add(s.cost, value)
	return nil
}

func (s *usageSum) usage() (contract.Usage, error) {
	out := s.total
	if s.cost == nil {
		return out, nil
	}
	text := formatDecimal(s.cost, s.scale)
	if len(text) > maxCostBytes {
		return out, errors.New("engine: the summed cost does not fit a number literal")
	}
	cost := contract.Decimal(text)
	out.CostUSD = &cost
	return out, nil
}

// parseDecimal reads a non-negative JSON number as digits times ten to the power
// of minus scale, with scale at least zero.
func parseDecimal(text string) (*big.Int, int, error) {
	mantissa, exponent := text, 0
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		n, err := strconv.Atoi(text[i+1:])
		if err != nil || n > 1000 || n < -1000 {
			return nil, 0, errors.New("engine: unreadable cost exponent")
		}
		mantissa, exponent = text[:i], n
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	value, ok := new(big.Int).SetString(whole+fraction, 10)
	if !ok || value.Sign() < 0 {
		return nil, 0, errors.New("engine: unreadable cost")
	}
	scale := len(fraction) - exponent
	for ; scale < 0; scale++ {
		value.Mul(value, big.NewInt(10))
	}
	return value, scale, nil
}

func formatDecimal(value *big.Int, scale int) string {
	digits := value.String()
	if scale == 0 {
		return digits
	}
	if len(digits) <= scale {
		digits = strings.Repeat("0", scale-len(digits)+1) + digits
	}
	whole, fraction := digits[:len(digits)-scale], strings.TrimRight(digits[len(digits)-scale:], "0")
	if fraction == "" {
		return whole
	}
	return whole + "." + fraction
}
