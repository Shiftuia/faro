package ui

import (
	"net/http"

	"github.com/Shiftuia/faro/contract"
)

// task renders /ui/tasks/{id}, one task's detail. An unknown or malformed id
// and a refused caller both come back from the same gating read,
// /v1/tasks/{id}.
func (s *server) task(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auth := authHeader(r)
	id := r.PathValue("id")
	detail, fail := fetch[contract.TaskDetail](ctx, s.reads, auth, "/v1/tasks/"+id, schemaTaskDetail)
	switch {
	case fail == nil:
		s.renderPage(w, r, "task.html", buildTask(detail))
	case isAuthFailure(fail.status):
		s.smallStatus(w, r, fail.status)
	case fail.status == http.StatusNotFound:
		s.notFound(w, r)
	default:
		// A non-auth, non-404 failure of the gating read never changes the page
		// status: the page renders with every block empty and the one error.
		s.renderPage(w, r, "task.html", taskView{Error: fail.message})
	}
}

func buildTask(detail contract.TaskDetail) taskView {
	v := taskView{
		ID: string(detail.Task.ID), Title: detail.Task.Spec.Title, State: string(detail.Task.State),
		Stage: keyOrEmpty(detail.Task.CurrentStage), WorkType: string(detail.Task.WorkType.Name),
	}
	if detail.Task.Outcome != nil {
		v.Outcome = string(detail.Task.Outcome.Code)
	}
	v.Created = absolute(detail.Task.CreatedAt)
	v.Updated = absolute(detail.Task.UpdatedAt)
	v.Closed = absolutePtr(detail.Task.ClosedAt)
	v.ParentTaskID = uuidOrEmpty(detail.Task.ParentTaskID)
	v.RerunOfTaskID = uuidOrEmpty(detail.Task.RerunOfTaskID)
	v.Timeline = buildTimeline(detail.Timeline)
	v.Gates = buildTaskGates(detail.Gates)
	for _, wt := range detail.Waits {
		v.Waits = append(v.Waits, taskWaitRow{Text: renderWait(wt).Absolute()})
	}
	v.TotalsCost = usageCost(detail.Totals.Usage)
	v.TotalsRunningS = detail.Totals.RunningS
	v.TotalsWaitedS = detail.Totals.WaitedS
	return v
}

func uuidOrEmpty(id *contract.UUID) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

// buildTimeline reads only contract.TimelineRow, which carries no transcript
// or stream path: the task page never can, whatever else a run's record
// holds.
func buildTimeline(rows []contract.TimelineRow) timelineView {
	v := timelineView{}
	for _, r := range rows {
		row := timelineRow{
			Stage: string(r.Stage), Attempt: r.Attempt, State: string(r.State),
			Created: absolute(r.CreatedAt), Started: absolutePtr(r.StartedAt), Ended: absolutePtr(r.EndedAt),
			WaitedS: r.WaitedS, RunningS: r.RunningS, Cost: cost(r.Usage),
		}
		switch {
		case r.FailureClass != nil:
			row.Outcome = string(*r.FailureClass)
		case r.RoutingKey != nil:
			row.Outcome = string(*r.RoutingKey)
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

func buildTaskGates(gates []contract.GateRecord) gatesView {
	v := gatesView{}
	for _, g := range gates {
		v.Rows = append(v.Rows, taskGateRowOf(g))
	}
	return v
}

func taskGateRowOf(g contract.GateRecord) gateRow {
	row := gateRow{Kind: string(g.Kind), State: string(g.State), Question: g.Question, Deadline: absolutePtr(g.Deadline)}
	for _, o := range g.Options {
		row.Options = append(row.Options, gateOption{
			Text: "faro gate answer " + string(g.ID) + " " + string(o.ID), Label: string(o.Label),
		})
	}
	return row
}
