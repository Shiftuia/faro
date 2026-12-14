package step7_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Task 17707 (remote check placement), AC-1: the broker request follows the start job's placement. A job placed on
// the host (placement "host", only when a configured node could take the check) asks for its whole need granted now
// or declined (wait_timeout_s 0), so a check never waits in the broker while a node may free; a job placed on a node
// asks for capacity.host, the remote-check row, waiting as any other request; a job without placement (no node could
// take the check, task 24524 AC-1) is the request of today, waiting without bound (TestBrokerPortLifecycle's
// checkSubmit).
func TestLeaseRequestFollowsTheJobsPlacement(t *testing.T) {
	for _, tc := range []struct {
		name, placement string
		host            object
		timeout         any
		tokens, mem     func(capacity object) any
	}{
		{name: "host: the whole need, granted now or declined", placement: "host", timeout: json.Number("0"),
			tokens: func(c object) any { return c["cpu_tokens"] }, mem: func(c object) any { return c["mem_mib"] }},
		{name: "node: the host share, waiting", placement: "mini", host: object{"cpu_tokens": json.Number("1"), "mem_mib": json.Number("512")},
			timeout: nil, tokens: func(object) any { return json.Number("1") }, mem: func(object) any { return json.Number("512") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.startPort()
				cmd := b.prepare("placed-check-" + tc.placement)
				job := cmd.Payload["job"].(object)
				job["placement"] = tc.placement
				capacity := job["capacity"].(object)
				if tc.host != nil {
					capacity["host"] = tc.host
				}
				exec(t, b.peer, "UPDATE outbox SET payload_json=? WHERE id=?", encode(t, cmd.Payload), cmd.ID)

				b.finishPass(b.reconcilePort()) // Bind the durable submit intent.
				pass := b.reconcilePort()
				post := b.next(submit)
				dec := json.NewDecoder(strings.NewReader(post.body))
				dec.UseNumber()
				var actual object
				must(t, dec.Decode(&actual))
				timeout, present := actual["wait_timeout_s"]
				equal(t, present, true)
				equal(t, timeout, tc.timeout)
				equal(t, fmt.Sprint(actual["cpu_tokens"]), fmt.Sprint(tc.tokens(capacity)))
				equal(t, fmt.Sprint(actual["mem_mib"]), fmt.Sprint(tc.mem(capacity)))
				equal(t, actual["class"], any("work"))
				equal(t, actual["request_id"], any(string(cmd.ID)))

				view := b.view(cmd, 50, old, "queued", 1)
				view["request"] = actual
				post.json(t, http.StatusCreated, "lease", view)
				b.finishPass(pass)
			})
		})
	}
}
