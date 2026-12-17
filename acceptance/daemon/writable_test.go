package daemon_test

// A restart over the released `dev.repo-lite` v1 (`testdata/released/`) registers the shipped active version beside
// it once every repo has a `live_path` clone (refused naming the repo without one), and an active `rw-main` type with
// empty params passes every startup check (E3, E6).

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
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

// bindDevRepoLite gives the fixture what the shipped dev.repo-lite needs to run: the dev role, its bridge in its
// role.yaml, at a new agent-skills pin, its capacity rows, the harvest's scanner and identity, and the owner's own clone of every repo as
// its live path.
func (f *fixture) bindDevRepoLite(t *testing.T) {
	t.Helper()
	skills := filepath.Join(f.dir, "skills")
	role := filepath.Join(skills, "roles", "dev")
	must(t, os.MkdirAll(role, 0o700))
	put(t, filepath.Join(role, "role.yaml"), []byte(skillstest.Manifest("dev", skillstest.RW("dev.repo-lite", "dev.repo"))))
	put(t, filepath.Join(role, "instructions.md"), []byte("Change the fixture; it will never run.\n"))
	// The checkout holds research's active manifest, so the new pin has both roles active.
	runGit(t, skills, "add", "roles")
	runGit(t, skills, "commit", "-qm", "dev role")
	f.cfg["agent_skills"].(document)["ref"] = runGit(t, skills, "rev-parse", "HEAD")
	capacity := f.cfg["capacity"].(document)
	capacity["agent-build"] = document{"cpu_tokens": int64(1), "mem_mib": int64(4096)}
	capacity["check"] = document{"cpu_tokens": int64(1), "mem_mib": int64(2048)}
	f.cfg["git"] = document{"credential_helper": "/usr/bin/false",
		"author": document{"name": "Faro Harvest", "email": "faro@example.invalid"}}
	f.cfg["harvest"] = document{"gitleaks": gitleaksPath(t)}
	for _, r := range f.cfg["repos"].([]any) {
		repo := r.(document)
		live := filepath.Join(f.dir, "live-"+repo["id"].(string))
		runGit(t, f.dir, "init", "-q", live)
		repo["live_path"] = live
	}
	f.writeConfig(t)
}

// An installation that applied the released dev.repo-lite v1 keeps that row: restarting on the shipped declaration
// registers it beside the released one rather than refusing startup over a changed bundle under the same version.
// The shipped one is active and delivers into the owner's own clone of the task's repo, so serve refuses it while a
// configured repo has no live path, naming the type, its deliver stage and the repo, and starts once every repo has
// one.
func TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion(t *testing.T) {
	f := newFixture(t)
	types := filepath.Join(f.dir, "types")
	released, err := os.ReadFile("testdata/released/dev.repo-lite.v1.json")
	must(t, err)
	releasedSchema, err := os.ReadFile("testdata/released/result.dev.v1.json")
	must(t, err)
	shipped.WriteWorkTypes(t, types, map[string][]byte{
		"dev.repo-lite.json": released, "schemas/result.dev.v1.json": releasedSchema,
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
	// The shipped declaration names its own result schema; the released one's stays registered in the database.
	put(t, filepath.Join(types, "dev.repo-lite.json"), shipped.WorkType(t, "dev.repo-lite"))
	must(t, os.Remove(filepath.Join(types, "schemas", "result.dev.v1.json")))
	put(t, filepath.Join(types, filepath.FromSlash(devSchemaFile)), shipped.AllSchemas(t)[devSchemaFile])
	f.bindDevRepoLite(t)
	notes := f.cfg["repos"].([]any)[1].(document)
	live := notes["live_path"]
	notes["live_path"] = t.TempDir()
	f.writeConfig(t)
	refusal := start(t, faroBinary, f).refuse(t, exitDeadline)
	for _, word := range []string{"dev.repo-lite", "deliver", notes["id"].(string)} {
		if !strings.Contains(refusal, word) {
			t.Fatalf("startup with a live path that is no checkout for %s refused with %q, want it naming %s", notes["id"], refusal, word)
		}
	}

	notes["live_path"] = live
	f.writeConfig(t)
	again := start(t, faroBinary, f)
	again.awaitUnix(t, f.socket)
	status, listed := healthTypes(t, f)
	if status != "green" || !listsType(listed, listedType{"dev.repo-lite", current.Version, "active"}) {
		t.Fatalf("health %s listing %+v, want green with the shipped dev.repo-lite v%d active", status, listed, current.Version)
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
	implement["input_from"] = []any{"implement"}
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
