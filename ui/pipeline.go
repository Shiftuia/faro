package ui

import "github.com/Shiftuia/faro/contract"

// failedNode is the pipeline node whose latest attempt failed, the stage a
// cancelled task's outcome blames; a task has at most one.
func failedNode(pipeline []contract.PipelineNode) (node contract.PipelineNode, has bool) {
	for _, n := range pipeline {
		if n.State != nil && *n.State == contract.StageRunStateFailed {
			return n, true
		}
	}
	return contract.PipelineNode{}, false
}

// unavailableReason is the reason a pipeline marker carries, empty for a pipeline that was read.
func unavailableReason(m *contract.PipelineUnavailable) string {
	if m == nil {
		return ""
	}
	return m.Reason
}

// pipelineNode is pipeline's node of stage.
func pipelineNode(pipeline []contract.PipelineNode, stage contract.Key) (contract.PipelineNode, bool) {
	for _, n := range pipeline {
		if n.Stage == stage {
			return n, true
		}
	}
	return contract.PipelineNode{}, false
}

// activeRun is task's one active (waiting, starting, running or stopping)
// stage run among the queue's, if any.
func activeRun(runs []contract.QueueStageRunsElem, task contract.UUID) (contract.QueueStageRunsElem, bool) {
	for _, r := range runs {
		if r.TaskID == task {
			return r, true
		}
	}
	return contract.QueueStageRunsElem{}, false
}

func terminal(state contract.TaskState) bool {
	return state == contract.TaskStateDone || state == contract.TaskStateCancelled
}

// holdsAgentSlot is the one rule for a run that takes an agent slot, the scheduler's own: an
// execute run that is not waiting. Only such a run holds an agent_slots
// capacity and replaces the lane's cost with its own spend so far.
func holdsAgentSlot(r contract.QueueStageRunsElem) bool {
	return r.Kind == contract.StageKindExecute && r.State != contract.ActiveStageRunStateWaiting
}
