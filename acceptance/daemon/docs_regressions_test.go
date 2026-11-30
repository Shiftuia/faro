package daemon_test

import (
	"fmt"
	"strings"
	"testing"
)

// K-64. Count the named sqlc queries from their declarations so the
// specification's totals follow the repository.
func TestDaemonDocsMatchSQLQueryInventory(t *testing.T) {
	spec := string(readFile(t, "../../docs/SPEC.md"))
	total := 0
	for _, path := range []string{"db/queries/queue.sql", "db/queries/read_api.sql", "db/queries/write.sql"} {
		n := 0
		for line := range strings.SplitSeq(string(readFile(t, "../../"+path)), "\n") {
			if strings.HasPrefix(line, "-- name: ") {
				n++
			}
		}
		total += n
		want := fmt.Sprintf("`%s` (%d)", path, n)
		if !strings.Contains(spec, want) {
			t.Errorf("specification is missing the current query count %s", want)
		}
	}
	if want := fmt.Sprintf("%d in all", total); !strings.Contains(spec, want) {
		t.Errorf("specification is missing the current total %q", want)
	}
}

// K-64. The operator guidance should reflect the shipped CLI and API.
func TestDaemonSkillsDescribeWiredCLIAndReadAPI(t *testing.T) {
	engine := string(readFile(t, "../../.agents/skills/engine-write-loop/SKILL.md"))
	if !strings.Contains(engine, "task create") {
		t.Error("engine skill omits the shipped task create command")
	}
	triage := string(readFile(t, "../../.agents/skills/failure-triage/SKILL.md"))
	for _, endpoint := range []string{"GET /v1/health", "GET /v1/queue", "GET /v1/tasks/{id}"} {
		if !strings.Contains(triage, endpoint) {
			t.Errorf("failure-triage skill omits the live endpoint %s", endpoint)
		}
	}
	if strings.Contains(triage, "The daemon and these endpoints are not wired yet") {
		t.Error("failure-triage skill still calls the live read endpoints unwired")
	}
}
