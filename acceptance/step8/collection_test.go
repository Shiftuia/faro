package step8_test

import (
	"os"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// AC-6, INV-9. A unit can exit before the worker ever sees it live.
// Its owed start, end, successor and command closure commit together.
func TestFastExitCommitsStartedWithCompletion(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		b.units.setBadProbe(true)
		j := b.start(b.intake("fast-exit"), "execute")
		commits := b.watchCommits(j)
		b.finish(j)
		b.waitInactive(j)
		_ = read(t, b.file(j, "result.json"))
		want(t, b.state(j), "starting")
		want(t, b.countEvent(j, "stage_run.started"), 0)
		b.noEnd(j)

		b.units.setBadProbe(false)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
		want(t, b.started(j, false, false, 1).BrokerRef != nil, true)
		want(t, b.attempts(j, "start_job"), 1)
		want(t, b.process.count(), 1)
		commits.require(t, "stage_run.started", "stage_run.ended", "stage_run.created", "start_job:done")
	})
}

// G-2d, L-3. An invalid on-disk result cannot outrank the recorded stop.
// Exercise a wrong contract, an invalid body, and an invalid result envelope.
func TestCollectedResultMustFitStageBeforeStopPrecedence(t *testing.T) {
	for _, cause := range []string{"cancel", "capacity_lost"} {
		for _, corrupt := range []string{"wrong-schema", "bad-body", "bad-envelope", "mismatched-routing-key"} {
			t.Run(cause+"/"+corrupt, func(t *testing.T) {
				scenario(t, "hostres", func(b *lab) {
					t := b.t
					seen := make(chan contract.EventRecord, 1)
					resume := make(chan struct{})
					b.beforeEnd = holdFirstEnd(seen, resume)
					j := b.start(b.intake("collect-invalid-result"), "execute")
					b.started(j, false, true, 1)
					if cause == "cancel" {
						b.cancel(j.TaskID)
					} else {
						b.server.endAll("revoked", "operator_revoke")
						b.until("capacity loss", func() bool { return b.state(j) == "stopping" })
					}
					b.stopping(j, cause)
					b.stop(j)
					b.until("stop reached the running unit", func() bool { return b.units.stopped(j) })
					b.noEnd(j)

					event := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
					result := event.Payload["result"].(object)
					switch corrupt {
					case "wrong-schema":
						body := example[object](t, "delivery.vault")
						_, err := decode.Decode("faro/delivery.v1", encode(t, body))
						must(t, err)
						result = object{"schema": "faro/delivery.v1", "routing_key": "delivered", "body": body}
					case "bad-body":
						delete(result["body"].(object), "status")
					case "bad-envelope":
						delete(result, "routing_key")
					case "mismatched-routing-key":
						result["routing_key"] = "blocked"
					}
					must(t, os.WriteFile(b.file(j, "result.json"), encode(t, result), 0600))
					b.interrupt(j)
					report := b.waitTerminalReport(seen).Payload
					if cause == "cancel" {
						want(t, report["state"], any("stopped"))
					} else {
						want(t, report["state"], any("failed"))
						want(t, report["failure"].(object)["class"], any("capacity_lost"))
					}
					want(t, report["result"], nil)
					close(resume)
					if cause == "cancel" {
						b.cancelled(j, "stopped", "", 1)
					} else {
						b.terminal(j, "failed", "capacity_lost")
						b.retry(j, "")
					}
					want(t, scalar[bool](t, b.peer, "SELECT result_json IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
					want(t, b.process.count(), 1)
				})
			})
		}
	}
}

// L-3, L-3b. A blocked result can satisfy the schema while naming a default
// option the stage cannot use. The writer classifies it using the stop facts
// at commit, including a cancel that arrives while the stop's report is held.
func TestWriterClassifiesSemanticallyInvalidGraceResult(t *testing.T) {
	for _, mode := range []string{"cancel", "capacity_lost", "loss-then-cancel"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				seen := make(chan contract.EventRecord, 1)
				resume := make(chan struct{})
				b.beforeEnd = holdFirstEnd(seen, resume)
				j := b.start(b.intake("semantic-grace-result"), "execute")
				b.started(j, false, true, 1)
				if mode == "cancel" {
					b.cancel(j.TaskID)
					b.stopping(j, "cancel")
				} else {
					b.server.endAll("revoked", "operator_revoke")
					b.until("capacity loss", func() bool { return b.state(j) == "stopping" })
					b.stopping(j, "capacity_lost")
				}
				stop := b.stop(j)
				b.until("stop reached the running unit", func() bool { return b.units.stopped(j) })

				result := invalidBlockedResult(t)
				b.invocation(j).answer <- worker.InvocationResult{
					TerminalEvent: true, Result: result, Usage: processUsage,
					Stdout: []byte(stdout), Stderr: []byte(stderr),
				}
				report := b.waitTerminalReport(seen)
				want(t, *report.CausationID, stop.ID)
				checkReportShape(t, report, "stage_run_ended")
				equalJSON(t, encode(t, report.Payload["result"]), encode(t, result))
				b.noEnd(j)
				if mode == "loss-then-cancel" {
					b.cancel(j.TaskID)
					b.stopping(j, "cancel")
				}
				close(resume)

				state, failure := "stopped", ""
				if mode == "capacity_lost" {
					state, failure = "failed", "capacity_lost"
					b.terminal(j, state, failure)
					b.retry(j, stop.ID)
				} else {
					b.cancelled(j, state, failure, 1)
				}
				want(t, b.terminalCommand(j), stop.ID)
				want(t, b.commandState(j, "start_job"), "cancelled")
				want(t, b.commandState(j, "stop_job"), "done")
				want(t, scalar[bool](t, b.peer, "SELECT result_json IS NULL FROM stage_runs WHERE id=?", j.StageRunID), true)
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM invocations WHERE stage_run_id=?", j.StageRunID), 1)
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=?", j.TaskID), 0)
				want(t, scalar[int](t, b.peer, `SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.ended'
AND json_extract(payload_json, '$.state')=? AND coalesce(json_extract(payload_json, '$.failure.class'), '')=?
AND json_type(payload_json, '$.result')='null'`, j.StageRunID, state, failure), 1)
			})
		})
	}
}
