package task

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// rerunFits is the rule for an agent stage's rerun outcome, true for every other outcome that
// carries no rerun member: the member is an object exactly on rerun, and a rerun records no output (the tree
// is unchanged) and answers a failed integrate result, so a run that never saw a red merged check cannot
// skip the check stage and the review.
func rerunFits(runs []Run, stage contract.Key, res contract.EventPayloadStageRunEndedResult) bool {
	if res.RoutingKey != graph.Rerun {
		return res.Body["rerun"] == nil
	}
	_, evidence := res.Body["rerun"].(map[string]any)
	return evidence && res.Output == nil && answersFailedMergedCheck(runs, stage)
}

// answersFailedMergedCheck is whether the newest succeeded run before a run of stage, a question of stage's own
// aside (a decision gate between the return and the rerun changes nothing), is an integrate run that ended failed.
func answersFailedMergedCheck(runs []Run, stage contract.Key) bool {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || rec.ResultSchema == nil {
			continue
		}
		if rec.Stage == stage && *rec.RoutingKey == contract.StageOutcomeBlocked {
			continue
		}
		return *rec.ResultSchema == contract.OutputContractFaroResultIntegrateV2 && *rec.RoutingKey == contract.StageOutcomeFailed
	}
	return false
}
