package claudecli

import (
	"encoding/json"
	"testing"
)

func result(t *testing.T, member string) map[string]json.RawMessage {
	t.Helper()
	out := object([]byte(member))
	if out == nil {
		t.Fatalf("not an object: %s", member)
	}
	return out
}

const (
	done  = `{"is_error":false,"num_turns":3,"result":"done","total_cost_usd":0.5}`
	empty = `{"is_error":false,"num_turns":0,"result":"","total_cost_usd":0}`
	errored  = `{"is_error":true,"num_turns":0,"subtype":"error_during_execution"}`
)

func reading(t *testing.T, events ...string) *Reading {
	t.Helper()
	r := &Reading{}
	for _, event := range events {
		r.results = append(r.results, result(t, event))
	}
	return r
}

func TestErrorResultWithBareFieldsAfterARealOneDecidesTheTurn(t *testing.T) {
	got, ok := reading(t, done, errored).terminalEvent()
	if !ok || string(got["is_error"]) != "true" {
		t.Fatalf("terminal event = %v, %v; want the error result", got, ok)
	}
}

func TestAllEmptyResultsAreDecidedByTheLast(t *testing.T) {
	r := reading(t, empty, `{"is_error":false,"num_turns":0,"result":"","total_cost_usd":1}`)
	got, ok := r.terminalEvent()
	if !ok || string(got["total_cost_usd"]) != "1" {
		t.Fatalf("terminal event = %v, %v; want the last result", got, ok)
	}
}

func TestTrailingEmptyResultsDoNotZeroTheReportedCost(t *testing.T) {
	_, total := reading(t, done, empty).Accounting()
	if total != "0.5" {
		t.Fatalf("total cost = %q, want 0.5", total)
	}
}
