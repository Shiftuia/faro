package daemon_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// listedType is one work type as health lists it.
type listedType struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Status  string `json:"status"`
}

// healthTypes is the running daemon's health status and the work types it lists.
func healthTypes(t *testing.T, f *fixture) (string, []listedType) {
	t.Helper()
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, "http://faro/v1/health", "", nil)
	var health struct {
		Status    string       `json:"status"`
		WorkTypes []listedType `json:"work_types"`
	}
	must(t, json.Unmarshal(response(t, resp, err, http.StatusOK), &health))
	return health.Status, health.WorkTypes
}

func listsType(types []listedType, want listedType) bool {
	for _, got := range types {
		if got == want {
			return true
		}
	}
	return false
}

// An installation that applied the released dev.repo-lite v1 keeps that row: restarting on the shipped declaration
// registers it beside the released one rather than refusing startup over a changed bundle under the same version.
func TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion(t *testing.T) {
	f := newFixture(t)
	types := filepath.Join(f.dir, "types")
	released, err := os.ReadFile("testdata/released/dev.repo-lite.v1.json")
	must(t, err)
	shipped.WriteWorkTypes(t, types, map[string][]byte{
		"dev.repo-lite.json": released, devSchemaFile: shipped.AllSchemas(t)[devSchemaFile],
	})
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if _, listed := healthTypes(t, f); !listsType(listed, listedType{"dev.repo-lite", 1, "preview"}) {
		t.Fatalf("health lists %+v, want the released dev.repo-lite v1", listed)
	}
	p.terminate(t)

	var current struct {
		Version int `json:"version"`
	}
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &current))
	put(t, filepath.Join(types, "dev.repo-lite.json"), shipped.WorkType(t, "dev.repo-lite"))
	again := start(t, faroBinary, f)
	again.awaitUnix(t, f.socket)
	status, listed := healthTypes(t, f)
	if status != "green" || !listsType(listed, listedType{"dev.repo-lite", current.Version, "preview"}) {
		t.Fatalf("health %s listing %+v, want green with the shipped dev.repo-lite v%d", status, listed, current.Version)
	}
	again.terminate(t)
}

// An active work type whose rw stage runs on rw-main with no params passes every startup check, the workspace
// kind's own included: the writable workspace is built.
func TestServeStartsAnActiveRwMainType(t *testing.T) {
	f := newFixture(t)
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &d))
	d["name"], d["status"], d["version"] = "dev.rw-probe", "active", 1
	delete(d, "gaps")
	d["stages"] = d["stages"].([]any)[:1]
	implement := d["stages"].([]any)[0].(map[string]any)
	implement["agent"].(map[string]any)["role"] = "research"
	to := func(gate, end any) document { return document{"stage": nil, "gate": gate, "end": end} }
	d["edges"] = []any{
		document{"from": "implement", "on": "done", "to": to(nil, "checked")},
		document{"from": "implement", "on": "blocked", "to": to("decision", nil)},
	}
	raw, err := json.Marshal(d)
	must(t, err)
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), map[string][]byte{
		"dev.rw-probe.json": raw, devSchemaFile: shipped.AllSchemas(t)[devSchemaFile],
	})
	role := f.cfg["roles"].(document)["research"].(document)
	role["permission_ceiling"] = []any{"ro", "rw"}
	role["work_types"] = append(role["work_types"].([]any), "dev.rw-probe")
	f.cfg["capacity"].(document)[implement["capacity"].(string)] = document{"cpu_tokens": int64(1), "mem_mib": int64(4096)}
	// E4: an active rw stage records its tree through gitleaks under Faro's own identity.
	f.cfg["git"] = document{"credential_helper": "/usr/bin/false",
		"author": document{"name": "Faro Harvest", "email": "faro@example.invalid"}}
	f.cfg["harvest"] = document{"gitleaks": gitleaksPath(t)}
	f.writeConfig(t)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	status, listed := healthTypes(t, f)
	if status != "green" || !listsType(listed, listedType{"dev.rw-probe", 1, "active"}) {
		t.Fatalf("health %s listing %+v, want green with dev.rw-probe active", status, listed)
	}
	p.terminate(t)
}
