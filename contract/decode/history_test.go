package decode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// historyDoc reads a shipped document and lets edit change it, as an earlier release might have
// stored it.
func historyDoc(t *testing.T, path []string, pick func(map[string]any) map[string]any, edit func(map[string]any)) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc = pick(doc)
	edit(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func declaration(t *testing.T, edit func(decl, stage map[string]any)) []byte {
	t.Helper()
	return historyDoc(t, []string{"config", "work-types", "research.json"},
		func(m map[string]any) map[string]any { return m },
		func(m map[string]any) { edit(m, m["stages"].([]any)[0].(map[string]any)) })
}

func startJob(t *testing.T, edit func(job map[string]any)) []byte {
	t.Helper()
	return historyDoc(t, []string{"contracts", "examples", "command.start-job.json"},
		func(m map[string]any) map[string]any {
			return m["instance"].(map[string]any)["payload"].(map[string]any)
		},
		func(m map[string]any) { edit(m["job"].(map[string]any)) })
}

func TestHistoryDropsMembersALaterReleaseRemoved(t *testing.T) {
	decl := declaration(t, func(decl, stage map[string]any) {
		decl["retired_top_level"] = true
		stage["network"] = "none"
		stage["agent"].(map[string]any)["retired_nested"] = []any{1, 2}
		decl["edges"].([]any)[0].(map[string]any)["retired_in_array"] = "x"
	})
	v, err := DecodeHistory("faro/work-type.v2", decl)
	if err != nil {
		t.Fatalf("DecodeHistory of a declaration with removed members: %v", err)
	}
	wt := v.(*contract.WorkType)
	if wt.Name != "research" || len(wt.Stages) != 2 || wt.Stages[0].Agent == nil || wt.Stages[0].Agent.Role != "research" {
		t.Fatalf("decoded declaration lost its declared members: %+v", wt)
	}
	// The same bytes on a write path (config load, intake, a new command) stay refused.
	if _, err := Decode("faro/work-type.v2", decl); err == nil {
		t.Fatal("Decode accepted a declaration with undeclared members")
	}

	job := startJob(t, func(job map[string]any) { job["network"] = "none" })
	got, err := DecodeHistory("faro/command.v1#/$defs/payload/start_job", job)
	if err != nil {
		t.Fatalf("DecodeHistory of a start job with a removed member: %v", err)
	}
	if got.(*contract.CommandPayloadStartJob).Job.Stage != "execute" {
		t.Fatalf("decoded start job lost its declared members: %+v", got)
	}
	if _, err := Decode("faro/command.v1#/$defs/payload/start_job", job); err == nil {
		t.Fatal("Decode accepted a start job with an undeclared member")
	}
}

func TestHistoryStillRefusesBrokenDocuments(t *testing.T) {
	for name, doc := range map[string][]byte{
		"missing required member": declaration(t, func(_, stage map[string]any) { delete(stage, "kind") }),
		"wrong type":              declaration(t, func(decl, _ map[string]any) { decl["stages"] = "execute" }),
		"unknown enum value":      declaration(t, func(_, stage map[string]any) { stage["kind"] = "teleport" }),
		"not JSON":                []byte(`{"schema":`),
	} {
		if _, err := DecodeHistory("faro/work-type.v2", doc); err == nil {
			t.Errorf("%s: DecodeHistory accepted a broken declaration", name)
		}
	}
	job := startJob(t, func(job map[string]any) { delete(job, "paths") })
	if _, err := DecodeHistory("faro/command.v1#/$defs/payload/start_job", job); err == nil {
		t.Error("DecodeHistory accepted a start job without paths")
	}
	if _, err := DecodeHistory("faro/no-such.v1", []byte(`{}`)); err == nil {
		t.Error("DecodeHistory accepted an unknown schema")
	}
}
