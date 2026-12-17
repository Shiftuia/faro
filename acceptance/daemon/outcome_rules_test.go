package daemon_test

// declared-stage-outcomes: a task already running on a declaration stored before its execute stages declared outcome
// rules would be judged by no rule once the new release starts, so serve refuses to start until it is drained
// (ADR 0028): cancelled or resubmitted on the current declaration.
//
// A queued task pinned to a stored research version without outcome rules stops serve, naming the task, the type and
// the stage.

import (
	"encoding/json"
	"strings"
	"testing"
)

// A queued task pinned to research one version below the shipped one, stored without outcome rules, stops serve
// before any socket: the refusal names the task, the work type and the stage without rules, and appends nothing.
func TestServeRefusesALiveTaskPinnedToAStageWithoutOutcomeRules(t *testing.T) {
	f := newFixture(t)
	var d map[string]any
	must(t, json.Unmarshal(f.declaration, &d))
	d["version"] = d["version"].(float64) - 1
	for _, s := range d["stages"].([]any) {
		if a, ok := s.(map[string]any)["agent"].(map[string]any); ok {
			delete(a, "outcomes")
		}
	}
	f.declaration = jsonBytes(t, d)
	db, cfg := f.seedDB(t)
	task := string(seedTask(t, db, cfg, f.pin))
	before := countEvents(t, db)

	got := start(t, faroBinary, f).refuse(t, exitDeadline)
	for _, word := range []string{task, "research", "execute"} {
		if !strings.Contains(got, word) {
			t.Errorf("startup refusal should name %s, got:\n%s", word, got)
		}
	}
	if n := countEvents(t, f.openDB(t, "ro")); n != before {
		t.Errorf("the refused startup appended %d events", n-before)
	}
	assertMissing(t, f.socket)
}
