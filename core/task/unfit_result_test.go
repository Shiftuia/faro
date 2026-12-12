package task

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// deliveredBody is a delivery.v2 body of testGraph's vault target.
func deliveredBody() map[string]any {
	return map[string]any{"target": "vault", "status": "delivered", "ref": "notes/a.md", "commit": strings.Repeat("a", 40),
		"recovered": false, "rejection": nil, "detail": nil}
}

func rejectedBody() map[string]any {
	return map[string]any{"target": "vault", "status": "rejected", "ref": nil, "commit": nil,
		"recovered": false, "rejection": "path_exists", "detail": nil}
}

// mustBeUnfit checks that run took the invalid_output path and kept nothing of its result.
func mustBeUnfit(t *testing.T, d *applyDriver, run contract.UUID) {
	t.Helper()
	rec := d.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassInvalidOutput ||
		rec.Result != nil || rec.ResultSchema != nil || rec.RoutingKey != nil {
		t.Fatalf("run %s: %s (class %v, result %v, schema %v); want failed(invalid_output) keeping no result",
			rec.Stage, rec.State, rec.FailureClass, rec.Result != nil, rec.ResultSchema)
	}
	if outcome := d.state.Task.Record.Outcome; outcome != nil {
		t.Fatalf("an unfit result recorded the task outcome %+v", outcome)
	}
}

// Core reads an agent body's envelope and a delivery body in full; a result breaking either takes the
// invalid_output path whatever else it carries.
func TestAnUnfitResultTakesTheInvalidOutputPath(t *testing.T) {
	question := func(edit func(q map[string]any)) func(map[string]any) {
		return func(b map[string]any) { edit(b["question"].(map[string]any)) }
	}
	for _, tc := range []struct {
		name string
		body func() map[string]any
		edit func(map[string]any)
	}{
		{"question on done", researchDone, func(b map[string]any) { b["question"] = blockedQuestion("go", [2]string{"go", "Go"})["question"] }},
		{"null question on blocked", blockedBody, func(b map[string]any) { b["question"] = nil }},
		{"default naming no offered option", blockedBody, question(func(q map[string]any) { q["default_option"] = "cancel" })},
		{"question with NUL", blockedBody, question(func(q map[string]any) { q["text"] = "Proceed?\x00" })},
		{"question with BEL", blockedBody, question(func(q map[string]any) { q["text"] = "Which one\x07?" })},
		{"option label with ESC", blockedBody, question(func(q map[string]any) {
			q["options"].([]any)[0].(map[string]any)["label"] = "Take\x1b this"
		})},
		{"missing delivery target", deliveredBody, func(b map[string]any) { delete(b, "target") }},
		{"unknown delivery target", deliveredBody, func(b map[string]any) { b["target"] = "future" }},
		{"short commit", deliveredBody, func(b map[string]any) { b["commit"] = "a" }},
		{"commit with NUL", deliveredBody, func(b map[string]any) { b["commit"] = strings.Repeat("a", 20) + "\x00" + strings.Repeat("a", 19) }},
		{"null commit", deliveredBody, func(b map[string]any) { b["commit"] = nil }},
		{"null ref", deliveredBody, func(b map[string]any) { b["ref"] = nil }},
		{"ref with NUL", deliveredBody, func(b map[string]any) { b["ref"] = "notes/a\x00b.md" }},
		{"ref with ESC", deliveredBody, func(b map[string]any) { b["ref"] = "notes/a\x1bb.md" }},
		{"null rejection", rejectedBody, func(b map[string]any) { b["rejection"] = nil }},
		{"rejection that is no key", rejectedBody, func(b map[string]any) { b["rejection"] = "path exists" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			body := tc.body()
			run, schema := d.startedExecute(), testResult
			if _, ok := body["target"]; ok {
				d.accept(d.endedWith(run, testResult, researchDone()))
				run, schema = d.newestRun(), contract.OutputContractFaroDeliveryV2
				d.accept(d.admitted(run, nil, "second-brain"))
			}
			tc.edit(body)
			d.accept(d.endedWith(run, schema, body))
			mustBeUnfit(t, d, run)
		})
	}
}

func blockedBody() map[string]any { return blockedQuestion("go", [2]string{"go", "Go"}) }

// A decision question may break lines; the gate keeps it as asked.
func TestADecisionQuestionKeepsItsLineBreaks(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	body := blockedBody()
	const text = "Proceed?\nPlease choose."
	body["question"].(map[string]any)["text"] = text
	d.accept(d.endedWith(d.startedExecute(), testResult, body))
	if gate := d.state.Gates[0]; gate.Kind != contract.GateKindDecision || gate.Question != text {
		t.Fatalf("gate %+v, want a decision asking %q", gate, text)
	}
}

// A delivery's place is ref@commit within 512 characters, not bytes: a path of multibyte characters up to its
// 471-character bound ends the task done with that reference in its outcome and in the state change, one
// character more is unfit.
func TestDeliveryOutcomeReferenceIsBoundInCharacters(t *testing.T) {
	commit := strings.Repeat("a", 40)
	prefix := strings.Repeat("д", 120) + "/" + strings.Repeat("я", 120) + "/"
	// 471 characters + "@" + the 40-character commit are the schema's 512; the literal is not the code's limit.
	at471 := prefix + strings.Repeat("文", 471-utf8.RuneCountInString(prefix))
	if got := utf8.RuneCountInString(at471 + "@" + commit); got != 512 {
		t.Fatalf("fixture reference is %d characters, want the schema's 512", got)
	}
	for _, tc := range []struct {
		name, ref string
		fits      bool
	}{
		{"within the bound", "notes/д.md", true},
		{"at the bound", at471, true},
		{"over the bound", at471 + "z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedDeliver()
			body := deliveredBody()
			body["ref"] = tc.ref
			out := d.accept(d.endedWith(run, contract.OutputContractFaroDeliveryV2, body))
			if !tc.fits {
				mustBeUnfit(t, d, run)
				return
			}
			want := tc.ref + "@" + commit
			task := d.state.Task.Record
			var changed *contract.Outcome
			for _, ev := range out.Derived {
				if p, ok := ev.Payload.(contract.EventPayloadTaskStateChanged); ok {
					changed = p.Outcome
				}
			}
			if task.State != contract.TaskStateDone || task.Outcome == nil || task.Outcome.DeliveryRef == nil ||
				*task.Outcome.DeliveryRef != want || changed == nil || changed.DeliveryRef == nil || *changed.DeliveryRef != want {
				t.Fatalf("task %s with outcome %+v, change %+v; want done delivering %s", task.State, task.Outcome, changed, want)
			}
		})
	}
}

// Stored history is checked as it is read: a result whose status is not its routing key, or that carries a
// question on an edge to no decision, refuses the aggregate.
func TestAMalformedStoredResultFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(contract.StageRunRecordResult)
	}{
		{"status other than the routing key", func(b contract.StageRunRecordResult) { b["status"] = "blocked" }},
		{"question on done", func(b contract.StageRunRecordResult) {
			b["question"] = blockedQuestion("go", [2]string{"go", "Go"})["question"]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			d.accept(d.endedWith(run, testResult, researchDone()))
			tc.edit(*d.run(run).Result)
			d.failClosed(d.admitted(d.newestRun(), nil, "second-brain"))
		})
	}
}
