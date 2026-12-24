package ui

import (
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// finishedPage is how many closed tasks one page of Finished holds.
const finishedPage = 100

// closedPath reads one state's closed tasks below a seq, 0 for the newest.
func closedPath(state contract.TaskState, before int) string {
	path := "/v1/tasks?state=" + string(state) + "&limit=" + itoa(finishedPage)
	if before > 0 {
		path += "&before_seq=" + itoa(before)
	}
	return path
}

// closedPageOf is one page of Finished out of the done and cancelled pages read below one cursor: the finishedPage
// latest-submitted of both, newest closed first, and the cursor of the next page, "" on the last.
func closedPageOf(done, cancelled contract.TaskList) ([]contract.TaskSummary, string) {
	items := slices.Concat(done.Items, cancelled.Items)
	slices.SortFunc(items, func(a, b contract.TaskSummary) int { return int(b.Seq) - int(a.Seq) })
	next := ""
	if len(items) > finishedPage || done.NextBeforeSeq != nil || cancelled.NextBeforeSeq != nil {
		items = items[:min(len(items), finishedPage)]
		next = itoa(int(items[len(items)-1].Seq))
	}
	slices.SortStableFunc(items, func(a, b contract.TaskSummary) int {
		return strings.Compare(absolutePtr(b.ClosedAt), absolutePtr(a.ClosedAt))
	})
	return items, next
}

// buildRecent renders Finished's first page, dropping a task Now or Queue already claimed.
func buildRecent(reads screenReads, now time.Time, exclude map[string]bool) recentView {
	if reads.doneFail != nil {
		return recentView{Error: reads.doneFail.message}
	}
	if reads.cancelledFail != nil {
		return recentView{Error: reads.cancelledFail.message}
	}
	items, next := closedPageOf(reads.done, reads.cancelled)
	return recentView{Rows: recentRowsOf(items, now, exclude), Next: next}
}

// finished answers /ui/finished: a further page of Finished, as the rows the screen's table appends.
func (s *server) finished(w http.ResponseWriter, r *http.Request) {
	before, ok := beforeSeqOf(r.URL.RawQuery)
	if !ok {
		s.smallStatus(w, r, http.StatusBadRequest)
		return
	}
	var pages [2]contract.TaskList
	for i, state := range []contract.TaskState{contract.TaskStateDone, contract.TaskStateCancelled} {
		page, fail := fetch[contract.TaskList](r.Context(), s.reads, authHeader(r), closedPath(state, before), schemaTaskList)
		if fail != nil {
			status := fail.status
			if !isAuthFailure(status) {
				status = max(status, http.StatusInternalServerError)
			}
			s.smallStatus(w, r, status)
			return
		}
		pages[i] = page
	}
	items, next := closedPageOf(pages[0], pages[1])
	s.renderFragment(w, r, "finished", recentView{Rows: recentRowsOf(items, readClock(pages[0].ComputedAt), nil), Next: next})
}

// beforeSeqOf reads /ui/finished's query: nothing, or one positive before_seq.
func beforeSeqOf(raw string) (int, bool) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, false
	}
	if len(q) == 0 {
		return 0, true
	}
	values := q["before_seq"]
	if len(q) != 1 || len(values) != 1 {
		return 0, false
	}
	n, err := strconv.Atoi(values[0])
	return n, err == nil && n > 0
}

func recentRowsOf(items []contract.TaskSummary, now time.Time, exclude map[string]bool) []recentRow {
	var rows []recentRow
	for _, t := range items {
		if !exclude[string(t.ID)] && t.ClosedAt != nil {
			rows = append(rows, recentRowOf(t, now))
		}
	}
	return rows
}

func recentRowOf(t contract.TaskSummary, now time.Time) recentRow {
	row := recentRow{
		listCells: listCellsOf(t), Outcome: outcomeOf(t),
		Cost: taskCost(t.Usage), CostValue: costValue(&t.Usage),
		FinishedAt: string(*t.ClosedAt), Finished: timeOf(*t.ClosedAt, now),
		Duration: queueCell{Text: dash},
	}
	if t.OutcomeCode != nil {
		row.OutcomeCode = string(*t.OutcomeCode)
	}
	if s, ok := elapsedSeconds(t.CreatedAt, *t.ClosedAt); ok {
		row.Duration = queueCell{Text: shortDuration(s), Value: itoa(s)}
	}
	return row
}

// pipelineDoneFraction is Now's pipeline cell's sort value: the fraction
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
