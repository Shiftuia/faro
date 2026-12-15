package ui

import "github.com/Shiftuia/faro/contract"

// circleStates lists every circle state once, in the order the legend shows
// them.
var circleStates = []string{"gate", "gatefail", "run", "wait", "retry", "done", "fail", "skip", "pending"}

// stateWords is the legend's label of each state, unique per state: both
// gate states block the task on the owner, so both say "waiting on you",
// each led by what the owner is asked for.
var stateWords = map[string]string{
	"gate": "decision needed · waiting on you", "gatefail": "failed · waiting on you",
	"run": "running", "wait": "waiting for resources", "retry": "waiting to retry", "done": "done",
	"fail": "failed", "skip": "skipped", "pending": "pending",
}

// legendCircles is one circle of each state, named in words, for the
// screen's key.
func legendCircles() []circleView {
	out := make([]circleView, len(circleStates))
	for i, s := range circleStates {
		out[i] = circleView{State: s, Title: s, Label: stateWords[s]}
	}
	return out
}

// pipelineCircles renders a task's pipeline as one circle per node, the
// state of the first match of: the node is the task's open gate's stage,
// then the node's own run state (a run with no lease yet waits for
// resources, unless it follows a failed attempt: then it waits to retry),
// then, with no run at all, whether the task has already ended.
func pipelineCircles(pipeline []contract.PipelineNode, gate *contract.TaskSummaryOpenGate, gateKind contract.GateKind, terminal bool) []circleView {
	out := make([]circleView, len(pipeline))
	for i, n := range pipeline {
		out[i] = circleOf(n, gate, gateKind, terminal)
	}
	return out
}

func circleOf(n contract.PipelineNode, gate *contract.TaskSummaryOpenGate, gateKind contract.GateKind, terminal bool) circleView {
	title := string(n.Stage)
	if n.Attempt > 1 {
		title += " attempt " + itoa(n.Attempt)
	}
	return circleView{State: circleState(n, gate, gateKind, terminal), Title: title, Label: string(n.Stage)}
}

func circleState(n contract.PipelineNode, gate *contract.TaskSummaryOpenGate, gateKind contract.GateKind, terminal bool) string {
	if gate != nil && gate.Stage != nil && *gate.Stage == n.Stage {
		if gateKind == contract.GateKindFailure {
			return "gatefail"
		}
		return "gate"
	}
	if n.State == nil {
		if terminal {
			return "skip"
		}
		return "pending"
	}
	switch *n.State {
	case contract.StageRunStateRunning, contract.StageRunStateStopping:
		return "run"
	case contract.StageRunStateStarting:
		return "wait" // the broker has not granted the lease yet.
	case contract.StageRunStateWaiting:
		if n.Attempt > 1 && n.LastFailureClass != nil {
			return "retry"
		}
		return "wait"
	case contract.StageRunStateSucceeded:
		return "done"
	case contract.StageRunStateFailed:
		return "fail"
	case contract.StageRunStateStopped:
		return "skip" // cancelled mid run, shown the same as never run.
	default:
		return "skip"
	}
}
