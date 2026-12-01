package step9_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-1 and AC-2. The host runner rejects lexically invalid events before
// accepting their session id, updating accounting or permitting success.
// INV-3
func TestClaudeRejectsInvalidStreamLexemes(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		for _, row := range []struct {
			name, line string
		}{
			{"non-json-whitespace", "\u00a0" + `{"type":"system","session_id":"` + initialSession + `"}`},
			{"lone-surrogate", `{"type":"system","session_id":"` + initialSession + `","ignored":"\ud800"}`},
		} {
			t.Run(row.name, func(t *testing.T) {
				valid := forSession(fixture(t, "structured-ok"), "a1")
				f := fakeClaude(t, replay{stdout: append([]byte(row.line+"\n"), valid...)}, replay{stdout: []byte(row.line + "\n")})
				in := invocation(t, f)
				in.Job.Spec.Agent.Session.SessionID = initialSession
				for _, alone := range []bool{false, true} {
					got, err := bind().run(f.testContext(t), in, "claude", "subscription")
					must(t, err)
					if got.Result != nil || got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
						t.Errorf("lexically invalid event allowed success: alone=%t candidate=%t failure=%+v", alone, got.Result != nil, got.Failure)
					}
					if alone && (got.SessionID != nil || got.TerminalEvent) {
						t.Errorf("lexically invalid event supplied evidence: session=%t terminal=%t", got.SessionID != nil, got.TerminalEvent)
					}
				}
				f.count(t, 2)
			})
		}
	})
}
