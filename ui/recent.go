package ui

import (
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// recentLimit is the most tasks Recent keeps, newest closed first.
const recentLimit = 20

// buildRecent merges the done and cancelled lists by closed_at, newest
// first, dropping a task Now or Queue already claimed, and keeps 20.
func buildRecent(reads screenReads, now time.Time, exclude map[string]bool) recentView {
	if reads.doneFail != nil {
		return recentView{Error: reads.doneFail.message}
	}
	if reads.cancelledFail != nil {
		return recentView{Error: reads.cancelledFail.message}
	}
	items := closedItems(reads.done.Items, reads.cancelled.Items, exclude)
	sort.SliceStable(items, func(i, j int) bool { return *items[i].ClosedAt > *items[j].ClosedAt })
	if len(items) > recentLimit {
		items = items[:recentLimit]
	}
	v := recentView{}
	for _, t := range items {
		v.Rows = append(v.Rows, recentRowOf(t, now))
	}
	return v
}

func closedItems(done, cancelled []contract.TaskSummary, exclude map[string]bool) []contract.TaskSummary {
	var out []contract.TaskSummary
	for _, t := range done {
		if !exclude[string(t.ID)] && t.ClosedAt != nil {
			out = append(out, t)
		}
	}
	for _, t := range cancelled {
		if !exclude[string(t.ID)] && t.ClosedAt != nil {
			out = append(out, t)
		}
	}
	return out
}

func recentRowOf(t contract.TaskSummary, now time.Time) recentRow {
	row := recentRow{
		TaskID: string(t.ID), Seq: int(t.Seq), Title: t.Title, Tier: tierText(t.Tier), RefShort: dash,
		Circles: pipelineCircles(t.Pipeline, nil, "", true), PipelineDone: pipelineDoneFraction(t.Pipeline),
		Cost: taskCost(t.Usage), FinishedAt: absolutePtr(t.ClosedAt), Unavailable: unavailableReason(t.PipelineUnavailable),
	}
	if t.Usage.CostUSD != nil {
		row.CostValue = costValue(&t.Usage)
	}
	row.Outcome = outcomeOf(t)
	// The short local time keeps the last column inside the viewport; the
	// full stamp stays in title and data-v.
	row.Finished = timeOf(*t.ClosedAt, now)
	if t.DeliveryRef != nil {
		row.RefShort, row.RefTitle = refCell(*t.DeliveryRef, t.Seq)
		row.RefValue = row.RefShort
	}
	if s, ok := elapsedSeconds(t.CreatedAt, *t.ClosedAt); ok {
		row.DurationS, row.DurationText = s, shortDuration(s)
	}
	return row
}

// pipelineDoneFraction is Recent's pipeline cell's sort value: the fraction
// of the task's pipeline nodes whose latest attempt succeeded, 0 to 1.
func pipelineDoneFraction(pipeline []contract.PipelineNode) string {
	if len(pipeline) == 0 {
		return ""
	}
	done := 0
	for _, n := range pipeline {
		if n.State != nil && *n.State == contract.StageRunStateSucceeded {
			done++
		}
	}
	// A plain decimal, which the script's parseFloat reads whole; a ratio would read as its numerator.
	return new(big.Rat).SetFrac64(int64(done), int64(len(pipeline))).FloatString(6)
}

// refCell is a delivery ref in its short form, named by the task's seq:
// "faro/<seq>" for a task branch, "note #<seq>" for a note, then the
// short commit; the full ref is the title. A ref of neither shape keeps its
// path.
func refCell(ref string, seq contract.Seq) (short, title string) {
	path, commit := splitRef(ref)
	switch {
	case strings.HasSuffix(path, ".md"):
		path = "note #" + strconv.Itoa(int(seq))
	case strings.HasPrefix(path, "faro/"):
		path = "faro/" + strconv.Itoa(int(seq))
	}
	if commit == "" {
		return path, ref
	}
	return path + " · " + commit, ref
}

// outcomeOf names a closed task's outcome: the outcome code, with the
// failed stage and class added for a cancel that followed a failure.
func outcomeOf(t contract.TaskSummary) string {
	code := ""
	if t.OutcomeCode != nil {
		code = string(*t.OutcomeCode)
	}
	if code != string(contract.OutcomeCodeCancelled) {
		return code
	}
	if n, ok := failedNode(t.Pipeline); ok && n.LastFailureClass != nil {
		return code + " · " + string(n.Stage) + " · " + string(*n.LastFailureClass)
	}
	return code
}
