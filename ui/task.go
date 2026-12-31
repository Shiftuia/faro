package ui

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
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

// logLines is the most lines of a failed check's log the page shows.
const logLines = 60

func buildTask(detail contract.TaskDetail) taskView {
	t := detail.Task
	now := readClock(detail.ComputedAt)
	v := taskView{
		ID: string(t.ID), Title: t.Spec.Title, WorkType: string(t.WorkType.Name), Tier: tierText(t.Spec.Tier), State: taskStateWords(t.State),
		Created: timeOf(t.CreatedAt, now), Updated: timeOf(t.UpdatedAt, now), RerunOfTaskID: uuidOrEmpty(t.RerunOfTaskID),
		Cost: taskCost(detail.Totals.Usage), Estimate: estimateCost(detail.Totals.Estimate), Unpriced: unpricedNames(detail.Totals.Estimate),
		Running: exactDuration(detail.Totals.RunningS), Legend: legendCircles(),
	}
	if t.Outcome != nil {
		v.Outcome = string(t.Outcome.Code)
		if t.Outcome.DeliveryRef != nil && *t.Outcome.DeliveryRef != "" {
			short, title := refCell(*t.Outcome.DeliveryRef, t.Seq)
			v.Delivery = timeCell{Text: short, Title: title}
		}
	}
	if t.ClosedAt != nil {
		v.Closed = timeOf(*t.ClosedAt, now)
	}
	repos := make([]string, len(t.Spec.Repos))
	for i, r := range t.Spec.Repos {
		repos[i] = string(r.RepoID)
	}
	v.Repos = strings.Join(repos, ", ")
	open := openGate(detail.Gates)
	v.Pipeline = taskPipeline(detail, open)
	v.Unavailable = unavailableReason(detail.PipelineUnavailable)
	v.Gate = buildGate(open, now)
	v.Log = lastFailedCheck(detail.StageRuns)
	v.Landed = landedTree(detail.StageRuns)
	v.History = buildHistory(detail.Timeline, partialsOf(detail.StageRuns), now, t.State == contract.TaskStateCancelled)
	for _, wt := range detail.Waits {
		label := renderWait(wt)
		line := waitLine{Prefix: label.Prefix}
		if label.At != "" {
			line.When = timeOf(label.At, now)
		}
		v.Waits = append(v.Waits, line)
	}
	return v
}

// taskStateWords is a task state as the owner reads it: a blocked task is
// waiting on them.
func taskStateWords(s contract.TaskState) string {
	if s == contract.TaskStateBlocked {
		return "waiting on you"
	}
	return string(s)
}

func uuidOrEmpty(id *contract.UUID) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

func openGate(gates []contract.GateRecord) *contract.GateRecord {
	for i := range gates {
		if gates[i].State == contract.GateStateOpen {
			return &gates[i]
		}
	}
	return nil
}

// taskPipeline is the screen's circles for the task's pipeline, a stage run
// more than once marked with its attempt count.
func taskPipeline(detail contract.TaskDetail, gate *contract.GateRecord) []circleView {
	var open *contract.TaskSummaryOpenGate
	var kind contract.GateKind
	if gate != nil {
		// A gate that names no run sits at the task's current stage, as the list reads have it.
		open, kind = &contract.TaskSummaryOpenGate{Stage: detail.Task.CurrentStage}, gate.Kind
		for _, r := range detail.StageRuns {
			if gate.StageRunID != nil && r.ID == *gate.StageRunID {
				stage := r.Stage
				open.Stage = &stage
			}
		}
	}
	circles := pipelineCircles(detail.Pipeline, open, kind, terminal(detail.Task.State))
	for i, n := range detail.Pipeline {
		if n.Attempt > 1 {
			circles[i].Label += " ×" + itoa(n.Attempt)
		}
	}
	return circles
}

func buildGate(g *contract.GateRecord, now time.Time) *gateView {
	if g == nil {
		return nil
	}
	v := &gateView{Kind: string(g.Kind), Question: g.Question}
	if g.Deadline != nil {
		v.Deadline = timeOf(*g.Deadline, now)
	}
	for _, o := range g.Options {
		v.Options = append(v.Options, gateOption{
			Label: string(o.Label), Line: notify.AnswerCommand(g.Kind, string(g.ID), o.ID),
			Recommended: o.ID == g.DefaultOption,
		})
	}
	return v
}

// lastFailedCheck is the newest check run that routed "failed", with the
// tail of its log; nil when no check failed or its result carries no log.
func lastFailedCheck(runs []contract.StageRunRecord) *logView {
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if r.Kind != contract.StageKindCheck || r.RoutingKey == nil || *r.RoutingKey != contract.StageOutcomeFailed || r.Result == nil {
			continue
		}
		tail, _ := (*r.Result)["log_tail"].(string)
		lines := strings.Split(strings.TrimRight(tail, "\n"), "\n")
		if len(lines) > logLines {
			lines = lines[len(lines)-logLines:]
		}
		return &logView{Stage: string(r.Stage) + " attempt " + itoa(r.Attempt), Text: strings.Join(lines, "\n")}
	}
	return nil
}

// landedTree is the tree the newest landing put on main and the check run of the task that passed exactly it; nil
// when nothing landed.
func landedTree(runs []contract.StageRunRecord) *landedView {
	for _, r := range slices.Backward(runs) {
		if r.Kind != contract.StageKindIntegrate || r.RoutingKey == nil || r.TreeSHA == nil || r.Result == nil ||
			*r.RoutingKey != contract.StageOutcome(contract.IntegrateStatusLanded) {
			continue
		}
		v := &landedView{Tree: string(*r.TreeSHA), Short: string(*r.TreeSHA)[:7]}
		by, _ := (*r.Result)["checked_by"].(string)
		for _, checked := range runs {
			if string(checked.ID) == by {
				v.CheckedBy = string(checked.Stage) + " #" + itoa(checked.Attempt)
			}
		}
		return v
	}
	return nil
}

// partialsOf is the partial_output of each run that holds one, by run id.
func partialsOf(runs []contract.StageRunRecord) map[contract.UUID]contract.PartialOutput {
	out := map[contract.UUID]contract.PartialOutput{}
	for _, r := range runs {
		if r.PartialOutput != nil {
			out[r.ID] = *r.PartialOutput
		}
	}
	return out
}

// buildHistory reads only contract.TimelineRow, which carries no transcript
// or stream path: the task page never can, whatever else a run's record
// holds.
func buildHistory(rows []contract.TimelineRow, partials map[contract.UUID]contract.PartialOutput, now time.Time, taskCancelled bool) []historyRow {
	latest := map[contract.Key]int{}
	for _, r := range rows {
		latest[r.Stage] = max(latest[r.Stage], r.Attempt)
	}
	out := make([]historyRow, len(rows))
	for i, r := range rows {
		row := historyRow{Stage: string(r.Stage), Attempt: r.Attempt, Cost: runCost(r.Usage), Started: timeCell{Text: dash},
			Duration: dash, Runner: dash}
		row.Verdict, row.VerdictClass = verdictOf(r, latest[r.Stage] > r.Attempt, taskCancelled)
		if r.FailureClass != nil {
			row.Detail = string(*r.FailureClass)
			if *r.FailureClass == contract.FailureClassLimit {
				row.Detail += limitDetail(r, now)
			}
		}
		if r.Route != nil {
			row.Runner = string(r.Route.AccountID) + " \u00b7 " + string(r.Route.Model) + " \u00b7 " + string(r.Route.Effort)
			row.RunnerValue = row.Runner
			if r.ModelReported != nil {
				row.RunnerTitle = "reported " + string(*r.ModelReported)
			}
		}
		if p, ok := partials[r.StageRunID]; ok {
			// The timeline row carries no partial: the run's record does. The whole commit and its ref stay in the title.
			row.Detail += " \u00b7 partial " + string(p.Commit)[:7]
			row.DetailTitle = string(p.Commit) + " on " + p.Ref
		}
		if r.Usage != nil && r.Usage.CostUSD != nil {
			row.CostValue = string(*r.Usage.CostUSD)
		}
		if r.StartedAt != nil {
			row.Started, row.StartedValue = timeOf(*r.StartedAt, now), string(*r.StartedAt)
			row.Duration, row.DurationValue = exactDuration(r.RunningS), itoa(r.RunningS)
		}
		out[i] = row
	}
	return out
}

// limitDetail names whose limit a run hit and until when, from what the timeline row recorded; a part it did not
// record is left out, never guessed.
func limitDetail(r contract.TimelineRow, now time.Time) string {
	var parts []string
	if r.Route != nil {
		parts = append(parts, string(r.Route.AccountID))
	}
	if r.Limit != nil {
		if r.Limit.Pool != nil {
			parts = append(parts, string(*r.Limit.Pool))
		}
		if r.Limit.ResetsAt != nil {
			parts = append(parts, "until "+timeOf(*r.Limit.ResetsAt, now).Text)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " \u00b7 " + strings.Join(parts, " ")
}

// verdictOf is a run's one word for the owner and its colour class: a
// succeeded run's routing key, retried or failed for a failed run, never the
// state machine's own words.
func verdictOf(r contract.TimelineRow, laterAttempt, taskCancelled bool) (word, class string) {
	switch r.State {
	case contract.StageRunStateSucceeded:
		word = "done"
		if r.RoutingKey != nil {
			word = string(*r.RoutingKey)
		}
	case contract.StageRunStateFailed:
		word = "failed"
		if laterAttempt {
			word = "retried"
		}
	case contract.StageRunStateStopped:
		// A cancel ends the task as cancelled; any other stopped run was a halt's, whether or not its
		// stage has started again.
		word = "halted"
		if taskCancelled {
			word = "cancelled"
		}
	case contract.StageRunStateWaiting:
		word = "waiting"
	case contract.StageRunStateStarting, contract.StageRunStateRunning, contract.StageRunStateStopping:
		word = "running"
	}
	switch word {
	case "passed", "done", "delivered":
		return word, "verdict-green"
	case "failed":
		return word, "verdict-red"
	case "retried", "blocked", "waiting", "halted":
		return word, "verdict-amber"
	}
	return word, ""
}
