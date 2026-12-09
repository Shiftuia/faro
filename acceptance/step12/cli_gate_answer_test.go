package step12_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// answerRecorder answers every POST as the write API accepts one, keeping each body it was sent.
type answerRecorder struct{ bodies [][]byte }

func (a *answerRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.bodies = append(a.bodies, body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"schema":"faro.api.v1.accepted","event_id":"`+id(7)+`","seq":7,"replayed":false}`)
}

// Task 5482 AC-1. `faro gate answer` sends extend_budget's seconds as the answer's integer extend_budget_s with
// --extend-budget-s, and an option that needs none, one_more_traversal among them, without the member. Each body is a
// valid gate answer posted once to the gate's answer route.
func TestCLIGateAnswerSendsExtendBudgetSeconds(t *testing.T) {
	gate := id(30)
	for _, c := range []struct {
		args    []string
		option  string
		seconds any
	}{
		{[]string{"extend_budget", "--extend-budget-s", "1800", "--reason", "slow review"}, "extend_budget", float64(1800)},
		{[]string{"extend_budget", "--reason", "slow review", "--extend-budget-s", "60"}, "extend_budget", float64(60)},
		{[]string{"one_more_traversal", "--reason", "one more round"}, "one_more_traversal", nil},
		{[]string{"retry"}, "retry", nil},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			rec := &answerRecorder{}
			l := &loopback{h: rec}
			status, out, errOut := run(t, l, token, append([]string{"gate", "answer", gate}, c.args...)...)
			if status != 0 || errOut != "" {
				t.Fatalf("status %d, stderr %q; want 0 and nothing", status, errOut)
			}
			if _, err := decodeAccepted(out); err != nil {
				t.Fatalf("printed %q: %v", out, err)
			}
			want(t, len(l.seen), 1)
			want(t, l.seen[0].method+" "+l.seen[0].path, "POST /v1/gates/"+gate+"/answer")
			if _, err := decode.Decode("faro/gate.v1#/$defs/answer_request", rec.bodies[0]); err != nil {
				t.Fatalf("body %s is not a gate answer: %v", rec.bodies[0], err)
			}
			var body map[string]any
			must(t, json.Unmarshal(rec.bodies[0], &body))
			want(t, body["option"], any(c.option))
			seconds, has := body["extend_budget_s"]
			if c.seconds == nil && has {
				t.Fatalf("body %s carries extend_budget_s, want none for %s", rec.bodies[0], c.option)
			}
			if c.seconds != nil && seconds != c.seconds {
				t.Fatalf("body %s extend_budget_s %v, want %v", rec.bodies[0], seconds, c.seconds)
			}
		})
	}
}

// Task 5482 AC-1. extend_budget without --extend-budget-s, a value that is not an integer, and the flag on an option
// that takes none are usage errors: status 2, a message on stderr naming --extend-budget-s, nothing sent.
func TestCLIGateAnswerExplainsAMissingOrStrayBudget(t *testing.T) {
	gate := id(30)
	for _, args := range [][]string{
		{"extend_budget"},
		{"extend_budget", "--reason", "slow review"},
		{"extend_budget", "--extend-budget-s", "half an hour"},
		{"extend_budget", "--extend-budget-s", "1800.5"},
		{"extend_budget", "--extend-budget-s"},
		{"retry", "--extend-budget-s", "1800"},
		{"one_more_traversal", "--extend-budget-s", "1800"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l := &loopback{h: &answerRecorder{}}
			status, out, errOut := run(t, l, token, append([]string{"gate", "answer", gate}, args...)...)
			want(t, status, 2)
			want(t, out, "")
			want(t, len(l.seen), 0)
			if !strings.Contains(errOut, "--extend-budget-s") {
				t.Fatalf("stderr %q does not name --extend-budget-s", errOut)
			}
		})
	}
}
