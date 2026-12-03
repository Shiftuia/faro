package step7_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The hostres adapter maps no stage kind or profile: the lease request of a stage run carries the tokens and MiB of
// the config row its stage's capacity key names, as the start job resolved them.
func TestDeclaredCapacityReachesTheHostresRequest(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.cfg.Capacity = contract.ConfigCapacity{
			"agent": {CPUTokens: 2, MemMiB: 6144},
			"light": {CPUTokens: 1, MemMiB: 512},
		}
		b.startPort()
		cmd := b.prepare("declared-capacity")
		job := cmd.Payload["job"].(object)
		equal(t, encode(t, job["capacity"]), `{"cpu_tokens":2,"key":"agent","mem_mib":6144}`)
		post, pass := b.submitThroughPort(cmd)
		var body object
		must(t, json.Unmarshal([]byte(post.body), &body))
		equal(t, encode(t, []any{body["cpu_tokens"], body["mem_mib"]}), "[2,6144]")
		post.json(t, http.StatusCreated, "lease", b.view(cmd, 50, old, "granted", 1))
		b.finishPass(pass)
	})
}
