package step8_test

import (
	"os"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// G-2d, L-3. An invalid on-disk result cannot outrank the recorded stop.
// Exercise a wrong contract, an invalid body, and an invalid result envelope.
func TestCollectedResultMustFitStageBeforeStopPrecedence(t *testing.T) {
	for _, cause := range []string{"cancel", "capacity_lost"} {
		for _, corrupt := range []string{"wrong-schema", "bad-body", "bad-envelope", "mismatched-routing-key"} {
			t.Run(cause+"/"+corrupt, func(t *testing.T) {
				scenario(t, "hostres", func(b *lab) {
					t := b.t
					seen := make(chan terminalReport, 1)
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
					report := b.waitTerminalReport(seen).end.Payload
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
