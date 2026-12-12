package codex_test

import (
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// inputTooLarge is the error code the CLI names when a turn's input is longer than it accepts.
const inputTooLarge = "input_too_large"

// AC-1 (task 14282): a turn the CLI refuses because its input exceeds the maximum length is a protocol_error naming
// error_code input_too_large, never a limit, auth or transient failure: the ladder gates it at once instead of
// running the identical input again, and the owner reads why. The CLI says so in the turn's terminal failure, or,
// when turn/start itself was refused, only on stderr before exiting 1; both are typed alike, and neither is a
// candidate.
func TestCodexInputTooLargeIsAProtocolErrorNamingItsCode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		turn   func(t *testing.T) turn
		ending bool // the stream carries a terminal event
	}{
		{"turn failed", func(t *testing.T) turn {
			return turn{stdout: fixture(t, "input-too-large"), code: 1}
		}, true},
		{"turn start refused", func(t *testing.T) turn {
			stderr := read(t, filepath.Join("..", "..", "testdata", "codex", "input-too-large-exit.stderr"))
			return turn{stdout: fixture(t, "input-too-large-exit"), stderr: stderr, code: 1}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCodex(t)
			job := codexJob(t, f.root, newAccount(t, f.root))
			f.plan(t, tc.turn(t))
			got := runTurn(t, job)
			if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
				t.Fatalf("failure %+v, want %s: an identical input is never retried", got.Failure, contract.FailureClassProtocolError)
			}
			if got.Failure.ErrorCode == nil || *got.Failure.ErrorCode != inputTooLarge {
				t.Errorf("error code %v, want %s", got.Failure.ErrorCode, inputTooLarge)
			}
			if got.Failure.HTTPStatus != nil || got.Failure.ResetsAt != nil {
				t.Errorf("HTTP status %v, resets_at %v: the refusal names neither", got.Failure.HTTPStatus, got.Failure.ResetsAt)
			}
			if got.Result != nil || got.TerminalEvent != tc.ending {
				t.Errorf("result %v, terminal %v: want no candidate, terminal %v", got.Result, got.TerminalEvent, tc.ending)
			}
			if f.calls(t) != 1 {
				t.Errorf("%d codex processes, want the one turn", f.calls(t))
			}
		})
	}
}
