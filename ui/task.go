package ui

import (
	"net/http"

	"github.com/Shiftuia/faro/contract"
)

// task renders /ui/tasks/{id}, one task's detail. An unknown or malformed
// id and a refused caller both come back from the same gating read,
// /v1/tasks/{id}.
func (s *server) task(w http.ResponseWriter, r *http.Request) {
	s.renderTask(w, r, "task.html")
}

// taskLive answers /ui/tasks/{id}/live, that task page's own live region.
func (s *server) taskLive(w http.ResponseWriter, r *http.Request) {
	s.renderTask(w, r, "tasklive")
}

func (s *server) renderTask(w http.ResponseWriter, r *http.Request, name string) {
	detail, fail := fetch[contract.TaskDetail](r.Context(), s.reads, authHeader(r), "/v1/tasks/"+r.PathValue("id"), schemaTaskDetail)
	switch {
	case fail == nil:
		s.render(w, r, name, buildTask(detail))
	case isAuthFailure(fail.status):
		s.smallStatus(w, r, fail.status)
	case fail.status == http.StatusNotFound:
		s.notFound(w, r)
	default:
		// A non-auth, non-404 failure of the gating read never changes the
		// page status: it renders with every block empty and the one error,
		// the requested id kept so the live region still refetches itself.
		s.render(w, r, name, taskView{Error: fail.message, ID: r.PathValue("id")})
	}
}

// render writes a task page's full shell for "task.html", or its live
// fragment alone for any other name.
func (s *server) render(w http.ResponseWriter, r *http.Request, name string, data taskView) {
	if name == "task.html" {
		s.renderPage(w, r, name, data)
		return
	}
	s.renderFragment(w, r, name, data)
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
	v.RerunOfTaskID = uuidOrEmpty(detail.Task.RerunOfTaskID)
	v.Timeline = buildTimeline(detail.Timeline)
	v.Gates = buildTaskGates(detail.Gates)
	for _, wt := range detail.Waits {
		v.Waits = append(v.Waits, taskWaitRow{Text: renderWait(wt).Absolute()})
	}
	v.TotalsCost = taskCost(detail.Totals.Usage)
	v.TotalsRunningS = detail.Totals.RunningS
	v.TotalsWaitedS = detail.Totals.WaitedS
	return v
}

func keyOrEmpty(k *contract.Key) string {
	if k == nil {
		return ""
	}
	return string(*k)
}

func uuidOrEmpty(id *contract.UUID) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

// buildTimeline reads only contract.TimelineRow, which carries no
// transcript or stream path: the task page never can, whatever else a
// run's record holds.
func buildTimeline(rows []contract.TimelineRow) timelineView {
	v := timelineView{}
	for _, r := range rows {
		row := timelineRow{
			Stage: string(r.Stage), Attempt: r.Attempt, State: string(r.State),
			Created: absolute(r.CreatedAt), Started: absolutePtr(r.StartedAt), Ended: absolutePtr(r.EndedAt),
			WaitedS: r.WaitedS, RunningS: r.RunningS, Cost: runCost(r.Usage),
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
