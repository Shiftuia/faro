package ui

import (
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildNow renders Now: running and blocked tasks, gated ones first. It
// needs all three of its reads; any failure shows that error instead of a
// partial list.
func buildNow(reads screenReads, now time.Time) nowView {
	if reads.queueFail != nil {
		return nowView{Error: reads.queueFail.message}
	}
	if reads.blockedFail != nil {
		return nowView{Error: reads.blockedFail.message}
	}
	if reads.runningFail != nil {
		return nowView{Error: reads.runningFail.message}
	}
	v := nowView{}
	for _, t := range reads.blocked.Items {
		v.Items = append(v.Items, nowItemOf(t, reads.queue.StageRuns, now))
	}
	for _, t := range reads.running.Items {
		v.Items = append(v.Items, nowItemOf(t, reads.queue.StageRuns, now))
	}
	return v
}

func nowItemOf(t contract.TaskSummary, runs []contract.QueueStageRunsElem, now time.Time) nowItem {
	item := nowItem{
		TaskID: string(t.ID), Seq: int(t.Seq), Title: t.Title, WorkType: string(t.WorkType), Tier: tierText(t.Tier), Gated: t.OpenGate != nil,
		Circles: pipelineCircles(t.Pipeline, t.OpenGate, gateKindOf(t.OpenGate), terminal(t.State)),
		Cost:    taskCost(t.Usage), CostValue: costValue(&t.Usage), PipelineDone: pipelineDoneFraction(t.Pipeline),
		Unavailable: unavailableReason(t.PipelineUnavailable),
		Model:       queueCell{Text: dash}, Account: queueCell{Text: dash},
	}
	run, ok := activeRun(runs, t.ID)
	switch {
	case t.OpenGate != nil:
		gatePhraseInto(&item, t)
	case ok:
		runPhraseInto(&item, t, run, now)
	default:
		item.Phrase = "between stages"
	}
	return item
}

func gateKindOf(g *contract.TaskSummaryOpenGate) contract.GateKind {
	if g == nil {
		return ""
	}
	return g.Kind
}

// gatePhraseInto renders the phrase of a task whose open gate blocks it:
// what it asks, and the question in the title.
func gatePhraseInto(item *nowItem, t contract.TaskSummary) {
	g := t.OpenGate
	item.PhraseTitle = g.Question
	switch g.Kind {
	case contract.GateKindDecision:
		item.Phrase = "waiting on you · decision"
	case contract.GateKindAction:
		item.Phrase = "action needed · waiting on you"
	case contract.GateKindFailure:
		class := ""
		if g.Stage != nil {
			if n, ok := pipelineNode(t.Pipeline, *g.Stage); ok && n.LastFailureClass != nil {
				class = string(*n.LastFailureClass)
			}
		}
		item.Phrase = "failed"
		if class != "" {
			item.Phrase += " · " + class
		}
		item.Phrase += " · waiting on you"
	}
}

// runPhraseInto renders the phrase of a task's one active run: running,
// starting, stopping, a retry waiting out its backoff, or any other wait.
func runPhraseInto(item *nowItem, t contract.TaskSummary, run contract.QueueStageRunsElem, now time.Time) {
	stage := string(run.Stage)
	if holdsAgentSlot(run) {
		item.Cost, item.CostValue = runCost(run.UsageSoFar), costValue(run.UsageSoFar)
	}
	if run.Route != nil {
		m := string(run.Route.Model) + " · " + string(run.Route.Effort)
		item.Model = queueCell{Text: m, Value: m}
		item.Account = queueCell{Text: string(run.Route.AccountID), Value: string(run.Route.AccountID)}
	}
	switch run.State {
	case contract.ActiveStageRunStateRunning:
		item.Phrase = stage + " running " + runningFor(run, now)
	case contract.ActiveStageRunStateStopping:
		item.Phrase = stage + " stopping"
	case contract.ActiveStageRunStateWaiting:
		if hasWaitKind(run.Waits, contract.WaitKindRetryBackoff) {
			retryPhraseInto(item, t, run, now)
			return
		}
		waitingPhraseInto(item, stage, "waiting", run.Waits, now)
	case contract.ActiveStageRunStateStarting:
		waitingPhraseInto(item, stage, "starting", run.Waits, now)
	default:
		waitingPhraseInto(item, stage, "starting", run.Waits, now)
	}
}

func retryPhraseInto(item *nowItem, t contract.TaskSummary, run contract.QueueStageRunsElem, now time.Time) {
	wait := screenWait(now, run.Waits)
	item.Phrase, item.PhraseTitle = "retry "+wait.Text, wait.Title
	if n, ok := pipelineNode(t.Pipeline, run.Stage); ok && n.LastFailureClass != nil {
		item.Context = "attempt " + itoa(n.Attempt) + " after " + string(*n.LastFailureClass)
	}
}

func waitingPhraseInto(item *nowItem, stage, word string, waits []contract.Wait, now time.Time) {
	wait := screenWait(now, waits)
	item.Phrase, item.PhraseTitle = stage+" "+word, wait.Title
	if wait.Text != "" {
		item.Phrase += " · " + wait.Text
	}
}

func hasWaitKind(waits []contract.Wait, kind contract.WaitKind) bool {
	for _, w := range waits {
		if w.Kind == kind {
			return true
		}
	}
	return false
}
