package engine

import (
	"context"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// watchClientFailures runs in the transaction that closes a client-result task done: when the source's last
// limits.client_failure_alert_after such tasks all ended failed it raises the source's one client_failures alert
// (a client whose every task fails reaches the owner once, not per task), and any other done end clears it. A
// cancelled task is no done end, so it neither counts nor resets.
func (w *writer) watchClientFailures(ctx context.Context, before aggregate, after task.State) error {
	if before.state.Task == nil || after.Task == nil || !before.decl.Intake.ClientResult ||
		before.state.Task.Record.State == contract.TaskStateDone || after.Task.Record.State != contract.TaskStateDone {
		return nil
	}
	source, rec := after.Task.Record.Source, after.Task.Record
	if rec.Outcome == nil || w.cfg.Limits.ClientFailureAlertAfter < 1 {
		return nil
	}
	if rec.Outcome.Code != graph.FailedOutcome {
		return w.clearAlert(ctx, contract.AlertKindClientFailures, source.ID)
	}
	n := w.cfg.Limits.ClientFailureAlertAfter
	outcomes, err := w.q.ClientResultOutcomes(ctx, store.ClientResultOutcomesParams{
		SourceKind: string(source.Kind), SourceID: source.ID, MaxRows: int64(n),
	})
	if err != nil {
		return fmt.Errorf("engine: client results of %s: %w", source.ID, err)
	}
	if len(outcomes) < n {
		return nil
	}
	for _, o := range outcomes {
		if o != string(graph.FailedOutcome) {
			return nil
		}
	}
	return w.raiseAlert(ctx, contract.AlertKindClientFailures, source.ID, nil)
}
