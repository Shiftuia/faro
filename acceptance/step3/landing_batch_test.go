package step3_test

// Merge queue state-machine rules through pure core/task (AC-1, AC-2):
//   - stage_run.batched (joined, left, settled) applies only to a waiting run; a settled rider records its result
//     with no started_at, unit or broker_ref and transitions through the same edge rules as the carrier.
//   - A red merged_check on a shared tip (more than one member in the unchecked integrate result) charges no task's
//     merged_check/failed bound and splits the batch into two halves (ceil(n/2) and rest), creating a fresh waiting
//     integrate run for each member without following the failed edge; a solo red merged_check still follows failed
//     and charges bound 1.
//   - After a red shared tip, the next integrate job still reads the newest passed check (the task's own check, not
//     the newer failed merged_check), and the change to fold stays the task's own check commit.
//   - In dev.repo v19, implement/rerun routes to integrate so a rerun re-enters the landing queue.

import (
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

func (d *devWorld) batched(run contract.UUID, change contract.LandingBatchChange, batchID, causeEvent contract.UUID,
	res *contract.EventPayloadStageRunBatchedResult) task.Input {
	d.t.Helper()
	ev := d.envelope(contract.EventKindStageRunBatched, &run, system)
	ev.CausationID = ptr(causeEvent)
	ev.CausationKind = ptr(contract.EventRecordCausationKindEvent)
	return task.Input{
		Event: ev,
		Payload: contract.EventPayloadStageRunBatched{
			Change:  change,
			BatchID: batchID,
			Result:  res,
		},
	}
}

func sharedUncheckedBody(main, ownCommit, tip contract.GitSHA, members []map[string]any) map[string]any {
	return map[string]any{
		"status":     "unchecked",
		"main":       string(main),
		"commit":     string(ownCommit),
		"tip":        string(tip),
		"attempts":   1,
		"paths":      []any{},
		"checked_by": nil,
		"members":    members,
	}
}

// AC-1: stage_run.batched (joined, left, settled) applies only to a waiting run; settling a waiting rider ends the run
// succeeded with its stored result and no started_at, unit or broker_ref, and lands the task. Applying stage_run.batched
// to a non-waiting run, or with a mismatched result presence, is rejected.
func TestStageRunBatchedJoinedLeftAndSettled(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	check := d.passedCheck()
	batchID := uuid7(nsTask, 99)
	cause := uuid7(nsInput, 999)

	// Join, then leave (deferred due to batch-mate conflict), then re-join.
	d.advance(time.Second)
	d.accept(d.batched(integ, contract.LandingBatchChangeJoined, batchID, cause, nil))
	equal(t, "state after joined", d.run(integ).State, contract.StageRunStateWaiting)

	d.advance(time.Second)
	d.accept(d.batched(integ, contract.LandingBatchChangeLeft, batchID, cause, nil))
	equal(t, "state after left", d.run(integ).State, contract.StageRunStateWaiting)

	// Invalid payload combinations are rejected without changing state.
	d.advance(time.Second)
	d.reject(d.batched(integ, contract.LandingBatchChangeSettled, batchID, cause, nil), contract.RejectReasonInvalidTransition)
	body := landedBody(sha("b"), sha("f"), check)
	res := &contract.EventPayloadStageRunBatchedResult{
		Schema:     integrateSchema,
		RoutingKey: contract.StageOutcomeLanded,
		Body:       contract.EventPayloadStageRunBatchedResultBody(body),
	}
	d.advance(time.Second)
	d.reject(d.batched(integ, contract.LandingBatchChangeJoined, batchID, cause, res), contract.RejectReasonInvalidTransition)

	// Re-join and settle landed: rider ends succeeded without ever starting a unit or broker reservation.
	d.advance(time.Second)
	d.accept(d.batched(integ, contract.LandingBatchChangeJoined, batchID, cause, nil))
	d.advance(time.Second)
	d.accept(d.batched(integ, contract.LandingBatchChangeSettled, batchID, cause, res))

	rec := d.run(integ)
	equal(t, "settled rider state", rec.State, contract.StageRunStateSucceeded)
	if rec.StartedAt != nil || rec.Unit != nil || rec.BrokerRef != nil {
		t.Fatalf("settled rider recorded started_at=%v unit=%v broker_ref=%v, want all nil", rec.StartedAt, rec.Unit, rec.BrokerRef)
	}
	if rec.Result == nil || (*rec.Result)["checked_by"] != string(check) {
		t.Fatalf("settled rider result %v, want checked_by %s", rec.Result, check)
	}
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")

	// A non-waiting (already succeeded) run rejects stage_run.batched.
	d.advance(time.Second)
	d.reject(d.batched(integ, contract.LandingBatchChangeJoined, batchID, cause, nil), contract.RejectReasonInvalidTransition)
}

// AC-2: a red merged_check on a shared tip (2, 3 or 5 members) charges nobody's merged_check/failed bound and creates
// a fresh waiting integrate run for the member's split half without following the failed edge to implement; even two
// red shared tips in a row leave bound 1 untouched, and the next integrate job still reads the task's own passed check.
// A subsequent solo red merged_check (1 member) follows failed to implement and charges bound 1.
func TestSharedTipRedMergedCheckSplitsWithoutChargingAnyTask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int
		rider bool
	}{
		{"batch of 2 carrier", 2, false},
		{"batch of 3 rider", 3, true},
		{"batch of 5 rider", 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorldV9(t)
			_, integ := v9ToIntegrate(t, d)
			ownCheck := d.passedCheck()
			batchID := d.taskID
			if tc.rider {
				batchID = uuid7(nsTask, 50)
			}
			cause := uuid7(nsInput, 800)

			membersOf := func(n int, runID contract.UUID) []map[string]any {
				out := make([]map[string]any, 0, n)
				selfIdx := 0
				if tc.rider && n > 1 {
					selfIdx = 1
				}
				for i := range n {
					rid := uuid7(nsRunRnd, i+1)
					tid := uuid7(nsTask, 50+i)
					if i == selfIdx {
						rid, tid = runID, d.taskID
					}
					out = append(out, integrateMember(rid, tid, i+1, "unchecked", sha("c"), nil,
						"refs/faro/out/"+string(rid), nil))
				}
				return out
			}

			// Two red shared tips in a row: bound of 1 on merged_check/failed must not trip.
			for round := range 2 {
				tip := sha("c")
				if round == 1 {
					tip = sha("d")
				}
				ubody := sharedUncheckedBody(sha("e"), sha("2"), tip, membersOf(tc.size, integ))
				if tc.rider {
					d.advance(time.Second)
					d.accept(d.batched(integ, contract.LandingBatchChangeJoined, batchID, cause, nil))
					d.advance(time.Second)
					d.accept(d.batched(integ, contract.LandingBatchChangeSettled, batchID, cause,
						&contract.EventPayloadStageRunBatchedResult{
							Schema:     integrateSchema,
							RoutingKey: contract.StageOutcomeUnchecked,
							Body:       contract.EventPayloadStageRunBatchedResultBody(ubody),
							Output:     output(integ, sha("e"), tip),
						}))
				} else {
					d.admit(integ)
					d.finish(integ, integrateSchema, contract.StageOutcomeUnchecked, ubody, output(integ, sha("e"), tip))
				}
				m := d.next(integ, "merged_check")
				if tc.rider {
					d.advance(time.Second)
					d.accept(d.batched(m, contract.LandingBatchChangeSettled, batchID, cause,
						&contract.EventPayloadStageRunBatchedResult{
							Schema:     checkSchema,
							RoutingKey: contract.StageOutcomeFailed,
							Body:       contract.EventPayloadStageRunBatchedResultBody(checkBody("failed", tip)),
						}))
				} else {
					d.mergedCheckJob(m, integ, tip)
					d.finish(m, checkSchema, contract.StageOutcomeFailed, checkBody("failed", tip), nil)
				}
				d.mustTask(contract.TaskStateRunning)
				if g := d.openGate(); g != nil {
					t.Fatalf("red shared tip round %d opened gate %+v", round+1, *g)
				}
				// Must go straight to a fresh waiting integrate run, NOT implement.
				integ = d.next(m, "integrate")
				// Admitting the next integrate run must still pick the newest PASSED check (ownCheck), never the newer
				// failed merged_check, and fold the task's own check commit sha("2").
				if round == 1 {
					job := d.wantIntegrateJob(integ, ownCheck, sha("2"), sha("b"))
					if len(job.Spec.Integrate.Members) != 1 || job.Spec.Integrate.Members[0].Commit != sha("2") ||
						job.Spec.Integrate.Members[0].CheckedBy != ownCheck {
						t.Fatalf("after red shared tip, integrate member = %+v, want own commit %s checked_by %s",
							job.Spec.Integrate.Members, sha("2"), ownCheck)
					}
					// Now end solo unchecked -> solo red merged_check: THIS one charges bound 1 and returns to implement.
					soloBody := sharedUncheckedBody(sha("e"), sha("2"), sha("7"), membersOf(1, integ))
					d.finish(integ, integrateSchema, contract.StageOutcomeUnchecked, soloBody, output(integ, sha("e"), sha("7")))
					soloMC := d.next(integ, "merged_check")
					d.mergedCheckJob(soloMC, integ, sha("7"))
					d.finish(soloMC, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("7")), nil)
					d.mustTask(contract.TaskStateRunning)
					d.next(soloMC, "implement")
				}
			}
		})
	}
}

// AC-2: in dev.repo v19, implement/rerun after a solo red merged_check routes to integrate (re-entering the queue)
// instead of merged_check directly.
func TestDevRepoV19RerunReentersIntegrate(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	_, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
	d.admit(impl)
	rerunBody := v9Body("rerun")
	rerunBody["rerun"] = rerunEvidence()
	rerunBody["summary"] = rerunSummary
	d.finish(impl, implSchemaOf(d), "rerun", rerunBody, nil)
	requeued := d.next(impl, "integrate")
	d.admit(requeued)
	d.land(requeued, sha("b"), sha("f"))
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	want := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate", "merged_check",
		"implement", "integrate"}
	if !slices.Equal(stagesOf(d), want) {
		t.Fatalf("runs %v, want %v", stagesOf(d), want)
	}
}
