package task

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A result body is stored as reported, Unicode Markdown and line breaks included, and by value even where it holds
// typed Go arrays ([]string, []map[string]any): writing into the reported body after Apply leaves the stored result
// alone, and a later transition's state shares no array with the state it came from.
func TestTypedResultArraysAreStoredByValue(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	run := d.startedExecute()
	body := researchDone()
	body["document_md"] = "# Reclaim / Восстановление\n\n1. Resolve the lease.\n"
	body["open_questions"] = []string{"why?"}
	body["findings"] = []map[string]any{{"finding": "f", "evidence": "e"}}
	reported, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	d.accept(d.endedWith(run, testResult, body))
	want := storedResultJSON(t, d.run(run))
	if want != string(reported) {
		t.Fatalf("stored result %s, want the reported %s", want, reported)
	}

	body["open_questions"].([]string)[0] = "changed"
	body["findings"].([]map[string]any)[0]["finding"] = "changed"
	if got := storedResultJSON(t, d.run(run)); got != want {
		t.Fatalf("the stored result follows the reported body: %s, want %s", got, want)
	}

	before := d.state
	out := d.accept(d.admitted(d.newestRun(), nil, "second-brain"))
	stored := *out.State.Runs[0].Record.Result
	stored["open_questions"].([]string)[0] = "changed"
	stored["findings"].([]map[string]any)[0]["finding"] = "changed"
	if got := storedResultJSON(t, &before.Runs[0].Record); got != want {
		t.Fatalf("a later transition's state shares the stored result's arrays: %s, want %s", got, want)
	}
}

func storedResultJSON(t *testing.T, rec *contract.StageRunRecord) string {
	t.Helper()
	raw, err := json.Marshal(rec.Result)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
