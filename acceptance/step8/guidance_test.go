package step8_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// The stage guidance a prompt holds is the job's own, taken from the pinned declaration: a version and text no build
// has seen reach the prompt after the role's instructions and before the task, with no lookup by work type, version
// or stage that a declaration bump could miss.
func TestPromptTakesGuidanceFromTheJob(t *testing.T) {
	const guidance = "Weigh every source twice before you write the finding."
	var decl map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &decl))
	decl["version"] = 77
	for _, s := range decl["stages"].([]any) {
		if stage := s.(map[string]any); stage["id"] == "execute" {
			stage["agent"].(map[string]any)["guidance"] = guidance
		}
	}
	raw, err := json.Marshal(decl)
	must(t, err)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.pin(map[string][]byte{"research.json": raw})
		b.boot()
		j := b.start(b.intake("guidance-from-job"), "execute")
		want(t, j.Spec.Agent.WorkType.Version, 77)
		want(t, j.Spec.Agent.Guidance, guidance)
		b.started(j, false, true, 1)
		prompt := string(read(t, b.file(j, "prompt.md")))
		role, text, task := strings.Index(prompt, roleText), strings.Index(prompt, guidance), strings.Index(prompt, j.Spec.Agent.Task.BriefMD)
		if role < 0 || text < role || task < text {
			t.Fatalf("prompt lacks the job's guidance between the role's instructions and the task:\n%s", prompt)
		}
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}
