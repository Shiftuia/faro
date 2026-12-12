package task

import (
	"strings"
	"testing"
)

// The envelope question core reads holds the value rules of result-envelope.v1: no control character in any field
// (tab and line breaks in its text only), its text 1..4000, each option's id 1..64 with no ASCII space and no fixed
// option's id, each label 1..200 characters, and a default naming an offered option or, only under
// decision_auto_default, the fixed stopping one.
func TestEnvelopeQuestionValueRules(t *testing.T) {
	type field func(q map[string]any, s string)
	text := field(func(q map[string]any, s string) { q["text"] = s })
	id := field(func(q map[string]any, s string) {
		q["options"].([]any)[0].(map[string]any)["id"] = s
		q["default_option"] = s
	})
	label := field(func(q map[string]any, s string) { q["options"].([]any)[0].(map[string]any)["label"] = s })
	def := field(func(q map[string]any, s string) { q["default_option"] = s })
	check := func(t *testing.T, name string, set field, value string, autoDefault, want bool) {
		t.Helper()
		body := blockedQuestion("go", [2]string{"go", "Go"}, [2]string{"later", "Later"})
		set(body["question"].(map[string]any), value)
		if _, _, _, ok := parseEnvelopeQuestion(body, autoDefault); ok != want {
			t.Errorf("%s %q (auto-default %v): accepted %v, want %v", name, value, autoDefault, ok, want)
		}
	}
	for _, f := range []struct {
		name string
		set  field
	}{{"text", text}, {"option id", id}, {"label", label}, {"default", def}} {
		for _, c := range []string{"\x00", "\x07", "\x7f", "\u0085"} {
			check(t, f.name, f.set, "до"+c+"после", true, false)
		}
		check(t, f.name, f.set, "до\t\r\nпосле", true, f.name == "text")
	}
	for _, tc := range []struct {
		name string
		set  field
		max  int
	}{{"text", text, 4000}, {"option id", id, 64}, {"label", label, 200}} {
		check(t, tc.name, tc.set, "", true, false)
		check(t, tc.name, tc.set, "д", true, true)
		check(t, tc.name, tc.set, strings.Repeat("д", tc.max), true, true)
		check(t, tc.name, tc.set, strings.Repeat("д", tc.max+1), true, false)
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{{"continue research", false}, {"go-ahead.v1_x", true}, {"go ahead", true}, {"cancel", false}, {"cancel-later", true}} {
		check(t, "option id", id, tc.value, true, tc.want)
	}
	check(t, "default", def, "later", false, true)
	check(t, "default", def, "future", true, false)
	check(t, "default", def, "cancel", true, true)
	check(t, "default", def, "cancel", false, false)
}
