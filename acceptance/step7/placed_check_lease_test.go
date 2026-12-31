package step7_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Task 17707 (remote check placement), AC-1: the broker request follows the start job's placement. A job placed on
// a node asks for capacity.host, the remote-check row, and waits for it without bound (wait_timeout_s null); any other
// check asks for its whole need. Task 124767, AC-1: a job placed on the host carries grant_wait_s 0, so hostres grants
// the request at once or declines it (wait_timeout_s 0) and never queues it.
func TestLeaseRequestFollowsTheJobsPlacement(t *testing.T) {
	for _, tc := range []struct {
		name, placement string
		grantWait       any
		host            object
		timeout         any
		tokens, mem     func(capacity object) any
	}{
		{name: "host: the whole need, at once", placement: "host", grantWait: 0, timeout: json.Number("0"),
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
				if tc.grantWait != nil {
					job["timeouts"].(object)["grant_wait_s"] = tc.grantWait
				}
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

// AC-1, AC-2: a 0-token capacity row (both remote-check's capacity.host and a stage's own capacity)
// is requested from hostres as cpu_tokens = 0, and a cgroup grant with slice weight 100 and
// threads = 1 is accepted as held.
func TestZeroCPUTokenRowIsRequestedAsZero(t *testing.T) {
	for _, tc := range []struct {
		name      string
		placement string
		mutate    func(capacity object)
	}{
		{
			name: "node remote-check host share", placement: "mini",
			mutate: func(c object) { c["host"] = object{"cpu_tokens": json.Number("0"), "mem_mib": json.Number("512")} },
		},
		{
			name: "stage capacity row",
			mutate: func(c object) {
				c["cpu_tokens"] = json.Number("0")
				c["mem_mib"] = json.Number("512")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.startPort()
				cmd := b.prepare("zero-cpu-" + tc.name)
				job := cmd.Payload["job"].(object)
				if tc.placement != "" {
					job["placement"] = tc.placement
				}
				tc.mutate(job["capacity"].(object))
				exec(t, b.peer, "UPDATE outbox SET payload_json=? WHERE id=?", encode(t, cmd.Payload), cmd.ID)

				b.finishPass(b.reconcilePort())
				pass := b.reconcilePort()
				post := b.next(submit)
				dec := json.NewDecoder(strings.NewReader(post.body))
				dec.UseNumber()
				var actual object
				must(t, dec.Decode(&actual))
				equal(t, fmt.Sprint(actual["cpu_tokens"]), "0")
				equal(t, fmt.Sprint(actual["mem_mib"]), "512")
				equal(t, actual["wait_timeout_s"], any(nil))
				equal(t, actual["class"], any("work"))

				view := b.view(cmd, 51, old, "granted", 1)
				view["request"] = actual
				grant := view["grant"].(object)
				grant["mode"] = "cgroup"
				grant["slice"] = "res-work-L0193a6f255557aaa8bbbccccdddd0051.slice"
				grant["cpu_weight"] = 100
				grant["mem_high_mib"] = 512
				grant["mem_max_mib"] = 564
				grant["threads"] = 1
				env := grant["env"].(object)
				env["HOSTRES_SLICE"] = grant["slice"]
				env["HOSTRES_CPU"] = "0"
				env["HOSTRES_MEM_MIB"] = "512"
				for _, k := range []string{"OMP_NUM_THREADS", "MKL_NUM_THREADS", "NUMEXPR_MAX_THREADS", "OPENBLAS_NUM_THREADS"} {
					env[k] = "1"
				}
				post.json(t, http.StatusCreated, "lease", view)
				b.finishPass(pass)
				equal(t, value[string](t, b.peer, "SELECT broker_status FROM stage_runs WHERE id=?", *cmd.StageRunID), "held")
			})
		})
	}
}
