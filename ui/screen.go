package ui

import (
	"context"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// screen renders /ui/, the owner's queue and task overview.
func (s *server) screen(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auth := authHeader(r)
	queue, qFail := fetch[contract.Queue](ctx, s.reads, auth, "/v1/queue", schemaQueue)
	if qFail != nil && isAuthFailure(qFail.status) {
		s.smallStatus(w, r, qFail.status)
		return
	}
	health, hFail := fetch[contract.Health](ctx, s.reads, auth, "/v1/health", schemaHealth)
	blocked, blFail := fetch[contract.TaskList](ctx, s.reads, auth, "/v1/tasks?state=blocked&limit=100", schemaTaskList)
	escalated, esFail := fetch[contract.TaskList](ctx, s.reads, auth, "/v1/tasks?state=escalated&limit=10", schemaTaskList)
	recent, reFail := fetch[contract.TaskList](ctx, s.reads, auth, "/v1/tasks?limit=20", schemaTaskList)

	now := screenNow(queue, qFail)
	blockedDetails := map[string]detailResult{}
	if blFail == nil {
		blockedDetails = loadDetails(ctx, s.reads, auth, taskIDs(blocked.Items))
	}
	escalatedDetails := map[string]detailResult{}
	if esFail == nil {
		escalatedDetails = loadDetails(ctx, s.reads, auth, taskIDs(escalated.Items))
	}
	waitingDetails := map[string]detailResult{}
	if qFail == nil {
		waitingDetails = loadDetails(ctx, s.reads, auth, waitingTaskIDs(queue.StageRuns))
	}

	view := screenView{
		Health:   buildHealth(health, hFail, now),
		Running:  buildRunning(queue, qFail, now),
		Waiting:  buildWaiting(queue, qFail, waitingDetails, now),
		Gates:    buildGates(blocked, blFail, blockedDetails, now),
		Failed:   buildFailed(blocked, blFail, blockedDetails, escalated, esFail, escalatedDetails, now),
		Recent:   buildRecent(recent, reFail, now),
		Accounts: buildAccounts(queue, qFail, now),
	}
	s.renderPage(w, r, "screen.html", view)
}

// authHeader copies the incoming request's Authorization header(s) verbatim,
// so a missing or a repeated one reaches the read handler as it is.
func authHeader(r *http.Request) []string { return r.Header["Authorization"] }

func isAuthFailure(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// screenNow is the clock every relative time on the screen reads against:
// the queue's own computed_at, or the wall clock while that read has failed.
func screenNow(q contract.Queue, fail *readFailure) time.Time {
	if fail == nil {
		if at, err := time.Parse(time.RFC3339Nano, string(q.ComputedAt)); err == nil {
			return at
		}
	}
	return time.Now().UTC()
}

// detailResult is one task's /v1/tasks/{id} read: the document on success,
// or the failure every block that read feeds must show instead of a false
// "none".
type detailResult struct {
	detail contract.TaskDetail
	fail   *readFailure
}

// loadDetails fetches each listed task's detail, keyed by task id, keeping
// a failed or undecodable read's failure rather than dropping it: the
// caller decides which block that failure belongs to.
func loadDetails(ctx context.Context, reads http.Handler, auth []string, ids []contract.UUID) map[string]detailResult {
	out := make(map[string]detailResult, len(ids))
	for _, id := range ids {
		detail, fail := fetch[contract.TaskDetail](ctx, reads, auth, "/v1/tasks/"+string(id), schemaTaskDetail)
		out[string(id)] = detailResult{detail: detail, fail: fail}
	}
	return out
}

func taskIDs(items []contract.TaskSummary) []contract.UUID {
	ids := make([]contract.UUID, len(items))
	for i, t := range items {
		ids[i] = t.ID
	}
	return ids
}

// waitingTaskIDs are the tasks owning a waiting run: the detail reads
// buildWaiting needs for its retry attempt and failure-class context.
// A run's retry_backoff wait can fall out of the live wait list exactly at
// its due instant, so ownership is the run's own waiting state, not its
// momentary wait list.
func waitingTaskIDs(runs []contract.QueueStageRunsElem) []contract.UUID {
	var ids []contract.UUID
	for _, run := range runs {
		if run.State == contract.ActiveStageRunStateWaiting {
			ids = append(ids, run.TaskID)
		}
	}
	return ids
}

func buildHealth(h contract.Health, fail *readFailure, now time.Time) healthView {
	if fail != nil {
		return healthView{Error: "health unavailable"}
	}
	v := healthView{
		Status: string(h.Status), Revision: shortSHA(h.Revision),
		AgentSlots: itoa(h.Switches.AgentSlots), Paused: h.Switches.Paused,
		Broker: brokerText(h.Broker), EngineLagMs: h.Engine.LagMs,
	}
	v.AsOf, v.AsOfTitle = stamp(now, h.CheckedAt)
	for _, a := range h.OpenAlerts {
		v.OpenAlerts = append(v.OpenAlerts, string(a.Kind)+": "+string(a.Subject))
	}
	return v
}

func shortSHA(sha contract.GitSHA) string {
	s := string(sha)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func brokerText(b contract.HealthBroker) string {
	text := "unreachable"
	if b.Reachable {
		text = "reachable"
	}
	if !b.Compatible {
		text += ", incompatible"
	}
	if b.Health != nil {
		text += ", " + string(*b.Health)
	}
	return text
}

func buildRunning(q contract.Queue, fail *readFailure, now time.Time) runningView {
	if fail != nil {
		return runningView{Error: fail.message}
	}
	v := runningView{}
	for _, run := range q.StageRuns {
		if run.State == contract.ActiveStageRunStateWaiting {
			continue
		}
		v.Rows = append(v.Rows, runningRowOf(run, now))
	}
	return v
}

func runningRowOf(run contract.QueueStageRunsElem, now time.Time) runningRow {
	row := runningRow{
		TaskID: string(run.TaskID), Title: run.Title, Stage: string(run.Stage), Kind: string(run.Kind), State: string(run.State),
		RunningS: run.RunningS, Cost: cost(run.UsageSoFar),
	}
	row.Since, row.SinceTitle = stamp(now, run.Since)
	if run.Route != nil {
		row.CLI = string(run.Route.CLI)
		row.Model = string(run.Route.Model)
		row.Effort = string(run.Route.Effort)
		row.Account = string(run.Route.AccountID)
	}
	row.Wait = screenWait(now, run.Waits)
	return row
}

func buildWaiting(q contract.Queue, fail *readFailure, waitingDetails map[string]detailResult, now time.Time) waitingView {
	if fail != nil {
		return waitingView{Error: fail.message}
	}
	v := waitingView{}
	for _, t := range q.Tasks {
		row := waitingTaskRow{
			TaskID: string(t.Task.ID), Title: t.Task.Title, Position: t.Position,
			Class: string(t.Task.PriorityClass), Tier: string(t.Task.Tier), Wait: screenWait(now, t.Waits),
		}
		v.Tasks = append(v.Tasks, row)
	}
	for _, run := range q.StageRuns {
		if run.State != contract.ActiveStageRunStateWaiting {
			continue
		}
		result := waitingDetails[string(run.TaskID)]
		if result.fail != nil {
			v.Errors = append(v.Errors, result.fail.message)
			continue
		}
		row := waitingRunRow{
			TaskID: string(run.TaskID), Title: run.Title, Wait: screenWait(now, run.Waits),
			RetryContext: retryContext(result.detail, run.StageRunID),
		}
		v.Runs = append(v.Runs, row)
	}
	return v
}

// retryContext finds runID's own attempt in detail's timeline, then the
// previous attempt of that same stage, and names the failure that sent it
// back to retry.
func retryContext(detail contract.TaskDetail, runID contract.UUID) string {
	var attempt int
	var stage contract.Key
	found := false
	for _, row := range detail.Timeline {
		if row.StageRunID == runID {
			attempt, stage, found = row.Attempt, row.Stage, true
			break
		}
	}
	if !found {
		return ""
	}
	for _, row := range detail.Timeline {
		if row.Stage == stage && row.Attempt == attempt-1 && row.FailureClass != nil {
			return "attempt " + itoa(attempt) + " after " + string(*row.FailureClass)
		}
	}
	return ""
}

func buildRecent(list contract.TaskList, fail *readFailure, now time.Time) recentView {
	if fail != nil {
		return recentView{Error: fail.message}
	}
	v := recentView{}
	for _, t := range list.Items {
		row := recentRow{TaskID: string(t.ID), Title: t.Title, State: string(t.State), Stage: keyOrEmpty(t.CurrentStage)}
		if t.OutcomeCode != nil {
			row.Outcome = string(*t.OutcomeCode)
		}
		row.Updated, row.UpdatedTitle = stamp(now, t.UpdatedAt)
		v.Rows = append(v.Rows, row)
	}
	return v
}

func keyOrEmpty(k *contract.Key) string {
	if k == nil {
		return ""
	}
	return string(*k)
}

func buildAccounts(q contract.Queue, fail *readFailure, now time.Time) accountsView {
	if fail != nil {
		return accountsView{Error: fail.message}
	}
	v := accountsView{}
	for _, a := range q.Accounts {
		row := accountRow{
			ID: string(a.AccountID), CLI: string(a.CLI), Enabled: a.Enabled,
			Active:  itoa(a.ActiveRuns) + "/" + itoa(a.MaxConcurrent),
			Cost24h: usageCost(a.Usage24H), Cost7d: usageCost(a.Usage7D),
		}
		row.NoWindows = len(a.Windows) == 0
		for _, win := range a.Windows {
			row.Chips = append(row.Chips, chipOf(win, now))
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

func usageCost(u contract.Usage) string {
	if u.CostUSD == nil {
		return "0"
	}
	return string(*u.CostUSD)
}

func chipOf(w contract.LimitWindow, now time.Time) chip {
	status := "unknown"
	if w.Status != nil {
		status = string(*w.Status)
	}
	text := w.Window
	if w.ResetsAt != nil {
		if at, err := time.Parse(time.RFC3339Nano, string(*w.ResetsAt)); err == nil {
			d := at.Sub(now)
			if d < 0 {
				d = 0
			}
			text += " · resets in " + roughDuration(d)
		}
	}
	return chip{Text: text, Status: status}
}

func buildGates(blocked contract.TaskList, fail *readFailure, details map[string]detailResult, now time.Time) gatesView {
	if fail != nil {
		return gatesView{Error: fail.message}
	}
	v := gatesView{}
	for _, t := range blocked.Items {
		result := details[string(t.ID)]
		if result.fail != nil {
			v.Errors = append(v.Errors, result.fail.message)
			continue
		}
		gate, ok := openGate(result.detail.Gates)
		if !ok {
			continue
		}
		v.Rows = append(v.Rows, gateRowOf(t.ID, t.Title, gate, now))
	}
	return v
}

func openGate(gates []contract.GateRecord) (contract.GateRecord, bool) {
	for _, g := range gates {
		if g.State == contract.GateStateOpen {
			return g, true
		}
	}
	return contract.GateRecord{}, false
}

func gateRowOf(taskID contract.UUID, title string, g contract.GateRecord, now time.Time) gateRow {
	row := gateRow{TaskID: string(taskID), Title: title, Kind: string(g.Kind), State: string(g.State), Question: g.Question}
	row.Deadline, row.DeadlineTitle = stampPtr(now, g.Deadline)
	for _, o := range g.Options {
		row.Options = append(row.Options, gateOption{
			Text: "faro gate answer " + string(g.ID) + " " + string(o.ID), Label: string(o.Label),
		})
	}
	return row
}

func buildFailed(
	blocked contract.TaskList, blFail *readFailure, blockedDetails map[string]detailResult,
	escalated contract.TaskList, esFail *readFailure, escalatedDetails map[string]detailResult,
	now time.Time,
) failedView {
	if blFail != nil {
		return failedView{Error: blFail.message}
	}
	if esFail != nil {
		return failedView{Error: esFail.message}
	}
	v := failedView{}
	for _, t := range blocked.Items {
		// The list item's own open_gate already names the kind, so a failed
		// detail read only drops this block's row for a task actually bound
		// for it, not for every blocked task.
		if t.OpenGate == nil || t.OpenGate.Kind != contract.GateKindFailure {
			continue
		}
		result := blockedDetails[string(t.ID)]
		if result.fail != nil {
			v.Errors = append(v.Errors, result.fail.message)
			continue
		}
		gate, ok := openGate(result.detail.Gates)
		if !ok {
			continue
		}
		v.Rows = append(v.Rows, failureGateRowOf(t.ID, t.Title, gate, result.detail, now))
	}
	for _, t := range escalated.Items {
		result := escalatedDetails[string(t.ID)]
		if result.fail != nil {
			v.Errors = append(v.Errors, result.fail.message)
			continue
		}
		v.Rows = append(v.Rows, escalatedRowOf(t.ID, t.Title, result.detail, now))
	}
	return v
}

func failureGateRowOf(taskID contract.UUID, title string, g contract.GateRecord, detail contract.TaskDetail, now time.Time) failedRow {
	row := failedRow{TaskID: string(taskID), Title: title, WhenLabel: "opened", Stage: stageOf(detail.StageRuns, g.Context.StageRunID)}
	if g.Context.FailureClass != nil {
		row.Class = string(*g.Context.FailureClass)
	}
	row.When, row.WhenTitle = stamp(now, g.OpenedAt)
	return row
}

func stageOf(runs []contract.StageRunRecord, id *contract.UUID) string {
	if id == nil {
		return ""
	}
	for _, r := range runs {
		if r.ID == *id {
			return string(r.Stage)
		}
	}
	return ""
}

func escalatedRowOf(taskID contract.UUID, title string, detail contract.TaskDetail, now time.Time) failedRow {
	row := failedRow{TaskID: string(taskID), Title: title, WhenLabel: "closed"}
	if last := lastRun(detail.StageRuns); last != nil {
		row.Stage = string(last.Stage)
		if last.FailureClass != nil {
			row.Class = string(*last.FailureClass)
		}
	}
	row.When, row.WhenTitle = stampPtr(now, detail.Task.ClosedAt)
	return row
}

func lastRun(runs []contract.StageRunRecord) *contract.StageRunRecord {
	if len(runs) == 0 {
		return nil
	}
	return &runs[len(runs)-1]
}
