package engine

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestFaithful(t *testing.T) {
	const bad = "bad \xff byte"
	report := func(document, session string) contract.EventRecord {
		return contract.EventRecord{
			Kind: contract.EventKindStageRunEnded,
			Payload: contract.EventRecordPayload{
				"result":      map[string]any{"body": map[string]any{"document_md": document}},
				"invocations": []contract.Invocation{{SessionID: &session}},
			},
		}
	}
	document := func(r contract.EventRecord) any {
		return r.Payload["result"].(map[string]any)["body"].(map[string]any)["document_md"]
	}

	if got, ok := faithful(report("literal �", "s")); !ok || document(got) != "literal �" {
		t.Fatalf("valid text changed: ok=%v %v", ok, got.Payload)
	}
	original := report(bad, "s")
	got, ok := faithful(original)
	if !ok || document(got) != nil {
		t.Fatalf("an invalid result body must be emptied: ok=%v %v", ok, got.Payload)
	}
	if document(original) != bad {
		t.Fatal("faithful changed the caller's maps")
	}
	if _, ok := faithful(report("fine", bad)); ok {
		t.Fatal("invalid text outside the result body, in a typed value, was accepted")
	}
	if _, ok := faithful(report(bad, bad)); ok {
		t.Fatal("emptying the body must not hide invalid text elsewhere")
	}
	other := report(bad, "s")
	other.Kind = contract.EventKindCommandFinished
	if _, ok := faithful(other); ok {
		t.Fatal("only a stage_run.ended body settles as invalid_output")
	}
}
