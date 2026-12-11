package step12_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

const schemaWorkTypes = "faro/api-read.v1#/$defs/work_type_list"

// routedConfig gives cfg a [roles] row for every role the shipped
// declarations name, test-author with a default model, and a routing table
// whose tier-* rows route dev.repo's review and every implement stage, tie
// on dev.repo-lite's implement, and whose tier-S row and dev.repo
// write_tests row a tier-* read must not choose.
func routedConfig(t *testing.T, cfg contract.Config) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	candidate := func(model string) object { return object{"cli": "subscription", "model": model, "effort": "high"} }
	row := func(workType, stage, tier string, models ...string) object {
		var cs []any
		for _, m := range models {
			cs = append(cs, candidate(m))
		}
		return object{"work_type": workType, "stage": stage, "tier": tier, "candidates": cs}
	}
	role := func(ceiling string, model any, workTypes ...string) object {
		return object{"permission_ceiling": []any{ceiling}, "default_model": model, "work_types": workTypes}
	}
	doc["roles"] = object{
		"research":    role("ro", nil, "research"),
		"agent-run":   role("ro", nil, "agent.run"),
		"test-author": role("rw", candidate("tests-model"), "dev.repo"),
		"dev":         role("rw", nil, "dev.repo", "dev.repo-lite"),
		"reviewer":    role("ro", nil, "dev.repo"),
	}
	doc["routing"].(object)["table"] = []any{
		row("*", "*", "*", "primary-model"),
		row("dev.repo", "review", "*", "review-model", "fallback-model"),
		row("*", "implement", "*", "implement-model"),
		row("dev.repo-lite", "*", "*", "lite-model"),
		row("dev.repo", "implement", "S", "small-model"),
		row("dev.repo", "write_tests", "*", "table-tests-model"),
	}
	var out contract.Config
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &out))
	return out
}

// workTypesFixture loads every shipped declaration but dev.repo, which is v8
// as released (the pipeline these tests render), dev.repo-lite with its
// stages and edges listed in reverse, plus copies copy-01, copy-02, … of the
// shipped dev.repo-lite, after mutate changes the files; config is
// routedConfig.
func workTypesFixture(t *testing.T, copies int, mutate func(files map[string][]byte)) *fixture {
	t.Helper()
	files := shipped.AllWorkTypesReleased(t, "dev.repo", 8)
	for i := 1; i <= copies; i++ {
		var c object
		must(t, json.Unmarshal(files["dev.repo-lite.json"], &c))
		c["name"] = fmt.Sprintf("copy-%02d", i)
		files[c["name"].(string)+".json"] = []byte(encoded(t, c))
	}
	var dev object
	must(t, json.Unmarshal(files["dev.repo-lite.json"], &dev))
	slices.Reverse(dev["stages"].([]any))
	slices.Reverse(dev["edges"].([]any))
	files["dev.repo-lite.json"] = []byte(encoded(t, dev))
	if mutate != nil {
		mutate(files)
	}
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	f := setupWithDeclarations(t, routedConfig(t, cfg), files)
	shipped.SeedAllResultSchemas(t, f.db)
	write(t, f.db, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES ('checked', 'fixture', 1) ON CONFLICT DO NOTHING")
	return f
}

// workTypeItems are the read's items by name, and the names in the read's
// order.
func workTypeItems(t *testing.T, doc object) (map[string]object, []string) {
	t.Helper()
	byName := map[string]object{}
	var order []string
	for _, it := range list(t, doc["items"]) {
		o := it.(object)
		name := o["name"].(string)
		byName[name] = o
		order = append(order, name)
	}
	return byName, order
}

// stageOf is one expected stage of the read; role and model "" mean null.
func stageOf(stageID, kind, role, model string, permissions []string, gateKinds ...string) object {
	o := object{"id": stageID, "kind": kind, "role": nil, "model": nil, "permissions": []string{}, "gate_kinds": []string{}}
	if role != "" {
		o["role"] = role
	}
	if model != "" {
		o["model"] = model
	}
	if permissions != nil {
		o["permissions"] = permissions
	}
	if gateKinds != nil {
		o["gate_kinds"] = gateKinds
	}
	return o
}

// TestWorkTypeReadListsEveryLoadedDeclaration pins AC-1: GET /v1/work-types
// answers every declaration of the latest config.applied, sorted by name,
// each with its name, version, pin, status, summary, notify_on_end and
// entry; its stages in graph order, never the order the declaration lists
// them, each with kind, role, permissions, the tier-* routed model and the
// gate kinds its edges open; its edges as declared, bounds included.
func TestWorkTypeReadListsEveryLoadedDeclaration(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	doc := read(t, f.reads(at(minute)), "/v1/work-types", schemaWorkTypes)
	want(t, doc["schema"], any("faro.api.v1.work_type_list"))
	items, order := workTypeItems(t, doc)
	want(t, encoded(t, order), encoded(t, []string{"agent.run", "dev.repo", "dev.repo-lite", "research"}))

	for _, name := range order {
		d := f.types[contract.Key(name)]
		it := items[name]
		want(t, integer(t, it["version"]), d.Ref.Version)
		want(t, it["sha256"], any(string(d.Ref.SHA256)))
		want(t, it["status"], any("active"))
		want(t, encoded(t, it["gaps"]), "[]")
		want(t, it["summary"], any(d.Decl.Summary))
		want(t, it["notify_on_end"], any(d.Decl.NotifyOnEnd))
		want(t, it["entry"], any(string(d.Decl.Entry)))
		// The declaration's edges unchanged and in its order, bounds included.
		want(t, canon(t, []byte(encoded(t, it["edges"]))), canon(t, []byte(encoded(t, d.Decl.Edges))))
	}

	rw, ro := []string{"rw"}, []string{"ro"}
	for _, c := range []struct {
		name   string
		stages []object
	}{
		{"agent.run", []object{
			// Its edges end the task and open no gate.
			stageOf("execute", "execute", "agent-run", "primary-model", ro),
		}},
		{"dev.repo", []object{
			// The role's default model wins over a matching table row.
			stageOf("write_tests", "execute", "test-author", "tests-model", rw, "decision"),
			// The tier-S row is not a tier-* route.
			// The test return's bound opens a failure gate.
			stageOf("implement", "execute", "dev", "implement-model", rw, "decision", "failure"),
			stageOf("check", "check", "", "", nil, "failure"),
			// The first candidate of the most specific row.
			stageOf("review", "execute", "reviewer", "review-model", ro, "decision", "failure"),
			stageOf("deliver", "deliver", "", "", nil, "failure"),
			// A second conflict or red check after the merge opens a failure gate.
			stageOf("integrate", "integrate", "", "", nil, "failure"),
		}},
		{"dev.repo-lite", []object{
			// Two equally specific rows match: routing does not resolve.
			stageOf("implement", "execute", "dev", "", rw, "decision"),
			stageOf("check", "check", "", "", nil, "failure"),
			stageOf("deliver", "deliver", "", "", nil, "failure"),
		}},
		{"research", []object{
			stageOf("execute", "execute", "research", "primary-model", ro, "decision"),
			stageOf("deliver", "deliver", "", "", nil, "failure"),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := list(t, items[c.name]["stages"])
			if canon(t, []byte(encoded(t, got))) != canon(t, []byte(encoded(t, c.stages))) {
				t.Fatalf("stages\n got %s\nwant %s", encoded(t, got), encoded(t, c.stages))
			}
		})
	}

	var bounds []string
	for _, e := range list(t, items["dev.repo"]["edges"]) {
		edge := e.(object)
		if edge["max_traversals"] != nil {
			bounds = append(bounds, fmt.Sprintf("%s %s→%s ×%d", edge["on"], edge["from"],
				edge["to"].(object)["stage"], integer(t, edge["max_traversals"])))
		}
	}
	slices.Sort(bounds)
	want(t, encoded(t, bounds), encoded(t, []string{"changes review→implement ×2", "conflict integrate→implement ×1",
		"failed check→implement ×2", "failed integrate→implement ×1", "test_wrong implement→write_tests ×1"}))
}

// TestWorkTypeReadStatusAsDeclared pins AC-1's status and notify_on_end: a
// preview reads preview with its gaps, a declaration omitting status reads
// active, and one omitting notify_on_end reads false.
func TestWorkTypeReadStatusAsDeclared(t *testing.T) {
	f := workTypesFixture(t, 0, func(files map[string][]byte) {
		var lite, research object
		must(t, json.Unmarshal(files["dev.repo-lite.json"], &lite))
		lite["status"], lite["gaps"] = "preview", []any{"later", "sooner"}
		files["dev.repo-lite.json"] = []byte(encoded(t, lite))
		must(t, json.Unmarshal(files["research.json"], &research))
		delete(research, "status")
		delete(research, "notify_on_end")
		files["research.json"] = []byte(encoded(t, research))
	})
	items, _ := workTypeItems(t, read(t, f.reads(at(minute)), "/v1/work-types", schemaWorkTypes))
	want(t, items["dev.repo-lite"]["status"], any("preview"))
	want(t, encoded(t, items["dev.repo-lite"]["gaps"]), `["later","sooner"]`)
	want(t, items["research"]["status"], any("active"))
	want(t, items["research"]["notify_on_end"], any(false))
	want(t, items["dev.repo"]["notify_on_end"], any(true))
}

// TestWorkTypeReadCountsPinnedTasks pins AC-1's counts: open is the tasks
// pinned to that declaration that are queued, running or blocked, total
// every one of them; a task pinning another revision of the same name counts
// for neither, and that revision, loaded by no config.applied, is not
// listed.
func TestWorkTypeReadCountsPinnedTasks(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	f.seedTask(t, 10, "research", "queued")
	f.seedTask(t, 11, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "running"})
	f.seedTask(t, 12, "research", "running", stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
	f.openGate(t, 12, "failure", 120, gateTime)
	f.seedTask(t, 13, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeTask(t, 13, "done", "delivered", nil)
	f.seedTask(t, 14, "research", "cancelled")
	f.closeTask(t, 14, "cancelled", "cancelled", nil)
	f.seedTask(t, 20, "dev.repo-lite", "queued")
	f.seedTask(t, 21, "dev.repo-lite", "done")
	f.closeTask(t, 21, "done", "checked", nil)
	older := f.revision(t, "research", 1)
	f.seedTask(t, 30, older, "queued")
	f.seedTask(t, 31, older, "cancelled")
	f.closeTask(t, 31, "cancelled", "cancelled", nil)

	doc := read(t, f.reads(at(minute)), "/v1/work-types", schemaWorkTypes)
	items, order := workTypeItems(t, doc)
	want(t, encoded(t, order), encoded(t, []string{"agent.run", "dev.repo", "dev.repo-lite", "research"}))
	want(t, items["research"]["sha256"], any(string(f.types["research"].Ref.SHA256)))
	for name, counts := range map[string][2]int{"research": {3, 5}, "dev.repo-lite": {1, 2}, "dev.repo": {0, 0},
		"agent.run": {0, 0}} {
		tasks := items[name]["tasks"].(object)
		if got := [2]int{integer(t, tasks["open"]), integer(t, tasks["total"])}; got != counts {
			t.Errorf("%s pinned tasks open/total %v, want %v", name, got, counts)
		}
	}
}

// TestWorkTypeReadQueryCountIsConstant pins AC-1's read discipline: the read
// runs as many store statements over the four shipped declarations and one task
// as over 24 declarations with 96 tasks, half pinning older revisions.
func TestWorkTypeReadQueryCountIsConstant(t *testing.T) {
	statementsOf := func(f *fixture, items int) int {
		t.Helper()
		db, statements := countingReader(t, f)
		h := api.NewReadHandlerWith(db, f.cfg, api.ReadDeps{Now: at(minute), Host: hostFacts})
		read(t, h, "/v1/work-types", schemaWorkTypes)
		statements.take()
		doc := read(t, h, "/v1/work-types", schemaWorkTypes)
		ran := len(statements.take())
		want(t, len(list(t, doc["items"])), items)
		return ran
	}

	small := workTypesFixture(t, 0, nil)
	small.seedTask(t, 10, "research", "queued")

	large := workTypesFixture(t, 20, nil)
	n := 10
	for _, name := range slices.Sorted(maps.Keys(large.types)) {
		older := large.revision(t, name, 100+n)
		for _, key := range []contract.Key{name, older} {
			large.seedTask(t, n, key, "queued")
			large.seedTask(t, n+1, key, "cancelled")
			large.closeTask(t, n+1, "cancelled", "cancelled", nil)
			n += 2
		}
	}
	want(t, statementsOf(large, 24), statementsOf(small, 4))
}

// TestWorkTypeReadNeedsTheReadPermission pins AC-1's surface: the read is
// a /v1 read like the others, refused without a known bearer or the read
// permission.
func TestWorkTypeReadNeedsTheReadPermission(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	submitter := f.cfg.Clients[0]
	submitter.Name, submitter.TokenSHA256 = "submitter", digest("submit-only")
	submitter.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	f.cfg.Clients = append(f.cfg.Clients, submitter)
	h := f.reads(at(minute))
	refuse(t, h, "/v1/work-types", "", http.StatusUnauthorized, "unauthenticated")
	refuse(t, h, "/v1/work-types", "Bearer not-a-client", http.StatusUnauthorized, "unauthenticated")
	refuse(t, h, "/v1/work-types", "Bearer submit-only", http.StatusForbidden, "forbidden")
}
