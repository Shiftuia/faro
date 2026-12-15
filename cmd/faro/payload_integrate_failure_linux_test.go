//go:build linux

package main

// A failed integrate step names itself in the run's recorded end (task 3157): task 3051's failure left the stage
// run with no reason and only the journal knew it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestAnIntegrateRunWhoseFetchFailsRecordsTheStep(t *testing.T) {
	root := t.TempDir()
	r := newLandingRepos(t, root)
	missing := filepath.Join(root, "no-such-origin.git")
	runDir := integrateRunDir(t, root, r, r.checked, r.laptop, func(job map[string]any) {
		job["spec"].(map[string]any)["integrate"].(map[string]any)["remote"] = missing
	})
	_ = execPayload(t, runDir, &passingSandbox{})
	raw, err := os.ReadFile(filepath.Join(runDir, "exit.json"))
	if err != nil {
		t.Fatalf("the failed run recorded no end: %v", err)
	}
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	if err := json.Unmarshal(raw, &exit); err != nil {
		t.Fatal(err)
	}
	if exit.Failure == nil || exit.Failure.Class != contract.FailureClassTransient {
		t.Fatalf("the run's end %s, want a transient failure", raw)
	}
	want := contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Keyword: "fetch"}
	if !slices.Contains(exit.Failure.ValidatorErrors, want) {
		t.Errorf("the failure's validator errors %+v, want %+v among them", exit.Failure.ValidatorErrors, want)
	}
}
