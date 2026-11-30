package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPart2SIGINT(t *testing.T) {
	ev := events(t, "sigint.stdout.jsonl")
	last := ev[len(ev)-1]
	if last["type"] != "result" || last["is_error"] != true || last["subtype"] != "error_during_execution" {
		t.Errorf("SIGINT ends with %v/%v, is_error=%v, want result/error_during_execution, is_error=true",
			last["type"], last["subtype"], last["is_error"])
	}
}

func TestPart2SIGTERM(t *testing.T) {
	for i, e := range events(t, "sigterm.stdout.jsonl") {
		if e["type"] == "result" {
			t.Errorf("SIGTERM line %d contains a result event", i+1)
		}
	}
}

func TestPart2Auth401(t *testing.T) {
	ev := events(t, "auth-401.stdout.jsonl")
	last := ev[len(ev)-1]
	if last["type"] != "result" || last["subtype"] != "success" || last["is_error"] != true || last["api_error_status"] != float64(401) {
		t.Errorf("401 ends with %v/%v, is_error=%v, api_error_status=%v, want result/success, is_error=true, api_error_status=401",
			last["type"], last["subtype"], last["is_error"], last["api_error_status"])
	}
}

func TestPart2FiveHour429(t *testing.T) {
	for _, e := range events(t, "v1-five-hour-429.stdout.jsonl") {
		if e["type"] != "rate_limit_event" {
			continue
		}
		info, _ := e["rate_limit_info"].(map[string]any)
		if info["status"] != "rejected" || info["rateLimitType"] != "five_hour" {
			continue
		}
		if reset, ok := info["resetsAt"].(float64); !ok || reset <= 0 {
			t.Fatalf("rejected five-hour rate_limit_event has resetsAt=%v, want a positive number", info["resetsAt"])
		}
		return
	}
	t.Fatal("429 fixture has no rejected five-hour rate_limit_event")
}

func TestPart2MalformedMidstream(t *testing.T) {
	lines, tail := rawLines(read(t, dir+"malformed-midstream.stdout.jsonl"))
	if tail != "" {
		t.Fatal("malformed-midstream fixture must end with a newline")
	}
	invalid := 0
	for i, line := range lines {
		var event any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			invalid++
			if i == 0 || i == len(lines)-1 || strings.TrimSpace(line) == "" {
				t.Errorf("line %d must be a nonblank malformed line between complete events", i+1)
			}
		} else if _, ok := event.(map[string]any); !ok {
			t.Errorf("line %d must contain an event object", i+1)
		}
	}
	if invalid != 1 {
		t.Errorf("malformed-midstream fixture has %d lines that fail JSON decoding, want exactly 1", invalid)
	}
}
