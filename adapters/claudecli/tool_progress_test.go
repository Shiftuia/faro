package claudecli

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// The documented SDKToolProgressMessage is synthetic. The captured Read turn finishes
// before the CLI would send one. Even a hook's heartbeat confirms the session only.
func TestToolHeartbeatsConfirmTheSessionWithoutMovingTheStallDeadline(t *testing.T) {
	beat := strictStreamCapture(t, "documented-tool-heartbeat")
	synctest.Test(t, func(t *testing.T) {
		r := newReading(strictStreamSession)
		s := worker.NewLineStream(io.Discard, r.line)
		limits := worker.Limits{Wall: time.Hour, Stall: 15 * time.Minute}
		s.Start(time.Now().Add(-time.Minute))
		before, _ := s.Deadline(limits)
		hook := bytes.Replace(beat, []byte(`"Read"`), []byte(`"Hook"`), 1)
		for _, line := range [][]byte{beat, beat, hook} {
			_, _ = s.Write(line)
			select {
			case <-s.Activity():
				t.Error("heartbeat counted as progress")
			default:
			}
			if at, cause := s.Deadline(limits); cause != worker.WatchdogStall || !at.Equal(before) {
				t.Errorf("heartbeat changed stall deadline %v to %s at %v", before, cause, at)
			}
		}
		if !r.Confirmed() || r.HasTerminalEvent() {
			t.Fatal("heartbeats must confirm the session without ending the turn")
		}
	})
}

func TestToolProgressWithoutABooleanTrueHeartbeatResetsTheStallClock(t *testing.T) {
	beat := strictStreamCapture(t, "documented-tool-heartbeat")
	synctest.Test(t, func(t *testing.T) {
		for _, flag := range []string{"", `"heartbeat":false,`, `"heartbeat":"true",`} {
			r := newReading(strictStreamSession)
			s := worker.NewLineStream(io.Discard, r.line)
			limits := worker.Limits{Wall: time.Hour, Stall: 15 * time.Minute}
			s.Start(time.Now().Add(-time.Minute))
			_, _ = s.Write(bytes.Replace(beat, []byte(`"heartbeat":true,`), []byte(flag), 1))
			select {
			case <-s.Activity():
			default:
				t.Errorf("tool progress with flag %q raised no activity", flag)
			}
			if at, cause := s.Deadline(limits); cause != worker.WatchdogStall || !at.Equal(time.Now().Add(limits.Stall)) {
				t.Errorf("tool progress with flag %q did not reset the stall clock: %s at %v", flag, cause, at)
			}
		}
	})
}

// Use the captured tool_result to close the first call. The other heartbeats follow
// the same documented shape, with synthetic input that must never reach a failure.
func TestWatchdogDetailsCountDistinctWaitsAndIdentifyTheLongestUnfinishedCall(t *testing.T) {
	beat := func(id, name, seconds string) string {
		return fmt.Sprintf(`{"type":"tool_progress","session_id":%q,"heartbeat":true,"tool_use_id":%q,`+
			`"tool_name":%q,"elapsed_time_seconds":%s,"input":{"command":"private-input"},"command":"private-command"}`+"\n",
			strictStreamSession, id, name, seconds)
	}
	const readID = "toolu_fixture_04"
	lines := strings.Split(string(strictStreamCapture(t, "tool-use-ok")), "\n")
	finished := lines[3] + "\n"
	read := beat(readID, "Read", "120")
	// Only the maximum for this ID contributes, even if a shorter update arrives late.
	calls := beat(readID, "Read", "30") + read + beat(readID, "Read", "60") + finished + beat("second", "Bash", "75")
	longName := strings.Repeat("z", 65)
	for _, tc := range []struct {
		name, stream string
		numbers      []string
		running      string
	}{
		{"no heartbeat", lines[2] + "\n" + finished, nil, ""},
		{"ordinary progress", strings.Replace(read, `"heartbeat":true,`, "", 1), nil, ""},
		{"running", read, []string{"1", "120"}, "Read"},
		{"same tool twice", read + beat("second", "Read", "90"), []string{"2", "210", "120"}, "Read"},
		{"finished then running", calls, []string{"2", "195", "75"}, "Bash"},
		{"all finished", calls + strings.ReplaceAll(finished, readID, "second"), []string{"2", "195"}, ""},
		{"longest still running", calls + beat("third", "Hook", "30"), []string{"3", "225", "75"}, "Bash"},
		{"unprintable name", beat("bad", "unsafe-tool\nname", "45"), []string{"1", "45"}, ""},
		{"overlong name", beat("bad", longName, "45"), []string{"1", "45"}, ""},
		{"bad elapsed", read + beat(readID, "Read", "-60") + beat(readID, "Read", `"999"`), []string{"1", "120"}, "Read"},
		{"other session", strings.ReplaceAll(read, strictStreamSession, strictStreamForeign), nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := strictStreamReplay([]byte(tc.stream))
			for _, stop := range []struct {
				watchdog worker.Watchdog
				class    contract.FailureClass
				sig      contract.SHA256
			}{
				{worker.WatchdogWall, contract.FailureClassBudgetExhausted, "37deba54a544f7bca4c14a57808043c68816cda74c3ae1006f8dec414ab18a3b"},
				{worker.WatchdogStall, contract.FailureClassStalled, "798368f8b73b8193f611d7f6e7871b2fb827c05994e62e2a86a65d20e46992b4"},
			} {
				_, f := r.Outcome("faro/result.research.v2", "0193a1b2-c3d4-7e5f-8a9b-00000000c001", stop.watchdog, 143, false)
				if f == nil || f.Class != stop.class || f.Signature != stop.sig || f.Detail == nil {
					t.Fatalf("%s changed class or signature or lost detail: %+v", stop.watchdog, f)
				}
				detail, prefix := *f.Detail, string(stop.watchdog)+" watchdog fired"
				if !strings.HasPrefix(detail, prefix) || (tc.numbers == nil && detail != prefix+", exit 143") {
					t.Errorf("unexpected %s detail %q", stop.watchdog, detail)
				}
				numbers := strings.FieldsFunc(detail, func(c rune) bool { return c < '0' || c > '9' })
				for _, want := range tc.numbers {
					if !slices.Contains(numbers, want) {
						t.Errorf("detail %q missing wait figure %s", detail, want)
					}
				}
				for _, s := range []string{"Read", "Bash", "Hook", "unsafe-tool", "zzzz", "private-"} {
					if strings.Contains(detail, s) != (tc.running == s) {
						t.Errorf("detail %q must identify only the running tool %q", detail, tc.running)
					}
				}
			}
		})
	}
}
