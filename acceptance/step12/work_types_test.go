package step12_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

const schemaWorkTypes = "faro/api-read.v1#/$defs/work_type_list"

// routedConfig gives cfg a routing table whose tier-* rows route dev.repo's
// review over three clis and every implement stage, tie on dev.repo-lite's
// implement, and whose tier-S row and dev.repo write_tests row a tier-* read
// must not choose. Its accounts are primary-account (subscription), agy-1,
// codex-a, a disabled codex-disabled and codex-b, in that order; its capacity
// rows add agent-build and check to the example's agent and light.
func routedConfig(t *testing.T, cfg contract.Config) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	on := func(cli, model string) object { return object{"cli": cli, "model": model, "effort": "high"} }
	candidate := func(model string) object { return on("subscription", model) }
	row := func(workType, stage, tier string, candidates ...object) object {
		cs := []any{}
		for _, c := range candidates {
			cs = append(cs, c)
		}
		return object{"work_type": workType, "stage": stage, "tier": tier, "candidates": cs}
	}
	routing := doc["routing"].(object)
	routing["table"] = []any{
		row("*", "*", "*", candidate("primary-model")),
		row("dev.repo", "review", "*", on("agy", "review-model"), on("codex", "fallback-model"), candidate("last-model")),
		row("*", "implement", "*", candidate("implement-model")),
		row("dev.repo-lite", "*", "*", candidate("lite-model")),
		row("dev.repo", "implement", "S", candidate("small-model")),
		row("dev.repo", "write_tests", "*", candidate("table-tests-model")),
	}
	primary := list(t, routing["accounts"])[0].(object)
	account := func(id, cli string, enabled bool) object {
		a := object{}
		maps.Copy(a, primary)
		a["id"], a["cli"], a["enabled"] = id, cli, enabled
		a["token_file"] = "/home/fixture/.config/faro/" + id + "/auth.json"
		return a
	}
	routing["accounts"] = []any{primary, account("agy-1", "agy", true), account("codex-a", "codex", true),
		account("codex-disabled", "codex", false), account("codex-b", "codex", true)}
	capacity := doc["capacity"].(object)
	capacity["agent-build"] = object{"cpu_tokens": 2, "mem_mib": 6144}
	capacity["check"] = object{"cpu_tokens": 6, "mem_mib": 8192}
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

// loadedNames are the names of the declarations the fixture's config.applied loaded, sorted: every key of f.types that
// is its declaration's own name, so a revision pinned beside them (research@1) is not one.
func (f *fixture) loadedNames() []string {
	var names []string
	for key, d := range f.types {
		if key == d.Ref.Name {
			names = append(names, string(key))
		}
	}
	slices.Sort(names)
	return names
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

// stageOf is one expected stage of the read with no role, no route, no
// permission, no deliver target and no gate kind, on the capacity row of key;
// role, routes, permissions, target and gates fill those in.
func stageOf(stageID, kind, key string) object {
	return object{"id": stageID, "kind": kind, "role": nil, "routes": []object{}, "permissions": []string{},
		"capacity": capacityRows[key], "deliver_target": nil, "gate_kinds": []string{}}
}

// capacityRows are routedConfig's capacity rows as the read shows them, by key.
var capacityRows = map[string]object{
	"agent":       {"key": "agent", "cpu_tokens": 1, "mem_mib": 3072},
	"light":       {"key": "light", "cpu_tokens": 1, "mem_mib": 512},
	"agent-build": {"key": "agent-build", "cpu_tokens": 2, "mem_mib": 6144},
	"check":       {"key": "check", "cpu_tokens": 6, "mem_mib": 8192},
}

// withRole gives an expected stage its role and permissions.
func withRole(stage object, roleID string, permissions ...string) object {
	stage["role"], stage["permissions"] = roleID, permissions
	return stage
}

// withRoutes gives an expected stage its routes, each "cli model account" at effort
// high from source.
func withRoutes(stage object, source string, each ...string) object {
	var out []object
	for _, r := range each {
		f := strings.Fields(r)
		out = append(out, object{"cli": f[0], "model": f[1], "effort": "high", "account_id": f[2], "source": source})
	}
	stage["routes"] = out
	return stage
}

// withGates gives an expected stage the gate kinds its edges open.
func withGates(stage object, kinds ...string) object {
	stage["gate_kinds"] = kinds
	return stage
}

// withTarget gives an expected deliver stage its declared target.
func withTarget(stage object, deliverTarget string) object {
	stage["deliver_target"] = deliverTarget
	return stage
}

// TestWorkTypeReadListsEveryLoadedDeclaration pins AC-1: GET /v1/work-types
// answers every declaration of the latest config.applied, sorted by name,
// each with its name, version, pin, status, summary, notify_on_end and
// entry; its stages in graph order, never the order the declaration lists
// them, each with kind, role, permissions, the tier-* routes in the router's
// order (every candidate once per enabled account of its cli), its capacity
// row, a deliver stage's target and the gate kinds its edges open; its edges
// as declared, bounds included; its terminal outcomes as declared.
func TestWorkTypeReadListsEveryLoadedDeclaration(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	doc := read(t, f.reads(at(minute)), "/v1/work-types", schemaWorkTypes)
	want(t, doc["schema"], any("faro.api.v1.work_type_list"))
	items, order := workTypeItems(t, doc)
	want(t, encoded(t, order), encoded(t, f.loadedNames()))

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
		// Its terminal outcomes unchanged and in its order.
		want(t, encoded(t, it["terminal_outcomes"]), encoded(t, d.Decl.TerminalOutcomes))
	}

	for _, c := range []struct {
		name   string
		stages []object
	}{
		{"agent.run", []object{
			// Its edges end the task and open no gate.
			withRoutes(withRole(stageOf("execute", "execute", "agent"), "agent-run", "rw", "web"), "routing_table",
				"subscription primary-model primary-account"),
		}},
		{"dev.repo", []object{
			// The role's default model wins over a matching table row.
			withGates(withRoutes(withRole(stageOf("write_tests", "execute", "agent-build"), "test-author", "rw"), "role_default",
				"subscription tests-model primary-account"), "decision"),
			// The tier-S row is not a tier-* route.
			// The test return's bound opens a failure gate.
			withGates(withRoutes(withRole(stageOf("implement", "execute", "agent-build"), "dev", "rw"), "routing_table",
				"subscription implement-model primary-account"), "decision", "failure"),
			withGates(stageOf("check", "check", "check"), "failure"),
			// Every candidate of the most specific row in its order, each once per
			// enabled account of its cli in config order: the disabled codex
			// account is never tried.
			withGates(withRoutes(withRole(stageOf("review", "execute", "agent"), "reviewer", "ro"), "routing_table",
				"agy review-model agy-1", "codex fallback-model codex-a", "codex fallback-model codex-b",
				"subscription last-model primary-account"), "decision", "failure"),
			withGates(withTarget(stageOf("deliver", "deliver", "light"), "local-branch"), "failure"),
			// A second conflict or a fourth moved main opens a failure gate; integrate holds the light row (task 48775).
			withGates(stageOf("integrate", "integrate", "light"), "failure"),
			// The merged check is a check stage: a second red merged check opens a failure gate.
			withGates(stageOf("merged_check", "check", "check"), "failure"),
		}},
		{"dev.repo-lite", []object{
			// Two equally specific rows match: routing does not resolve, no route.
			withGates(withRole(stageOf("implement", "execute", "agent-build"), "dev", "rw"), "decision"),
			withGates(stageOf("check", "check", "check"), "failure"),
			withGates(withTarget(stageOf("deliver", "deliver", "light"), "local-branch"), "failure"),
		}},
		{"research", []object{
			withGates(withRoutes(withRole(stageOf("execute", "execute", "agent"), "research", "ro"), "routing_table",
				"subscription primary-model primary-account"), "decision"),
			withGates(withTarget(stageOf("deliver", "deliver", "light"), "vault"), "failure"),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := list(t, items[c.name]["stages"])
			if canon(t, []byte(encoded(t, got))) != canon(t, []byte(encoded(t, c.stages))) {
				t.Fatalf("stages\n got %s\nwant %s", encoded(t, got), encoded(t, c.stages))
			}
		})
	}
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
// every one of them, and open_all_revisions counts open tasks of that work
// type name across every pinned revision; a revision loaded by no
// config.applied is not listed.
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
	want(t, encoded(t, order), encoded(t, f.loadedNames()))
	want(t, items["research"]["sha256"], any(string(f.types["research"].Ref.SHA256)))
	pinned := map[string][3]int{"research": {3, 4, 5}, "dev.repo-lite": {1, 1, 2}}
	for _, name := range order {
		counts := pinned[name] // a declaration no seeded task pins counts none
		tasks := items[name]["tasks"].(object)
		if got := [3]int{integer(t, tasks["open"]), integer(t, tasks["open_all_revisions"]), integer(t, tasks["total"])}; got != counts {
			t.Errorf("%s pinned tasks open/open_all_revisions/total %v, want %v", name, got, counts)
		}
	}
}

// TestWorkTypeReadQueryCountIsConstant pins AC-1's read discipline: the read
// runs as many store statements over the shipped declarations and one task
// as over those plus 20 copies with four tasks per declaration, half
// pinning older revisions.
func TestWorkTypeReadQueryCountIsConstant(t *testing.T) {
	statementsOf := func(f *fixture, items int) int {
		t.Helper()
		db, statements := countingReader(t, f)
		h := api.NewReadHandlerWith(db, f.cfg, api.ReadDeps{Now: at(minute), Host: hostFacts, Roles: suiteRoles()})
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
	largeItems, smallItems := len(large.loadedNames()), len(small.loadedNames())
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
	want(t, statementsOf(large, largeItems), statementsOf(small, smallItems))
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

// AC-1, AC-2: GET /v1/work-types validates against api-read.v1 when a stage uses a 0-token capacity row.
func TestWorkTypeReadAllowsZeroCPUTokenCapacityRow(t *testing.T) {
	files := shipped.AllWorkTypesReleased(t, "dev.repo", 8)
	cfg := routedConfig(t, withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"}))
	cfg.Capacity["light"] = contract.CapacityRow{CPUTokens: 0, MemMiB: 512}
	f := setupWithDeclarations(t, cfg, files)
	shipped.SeedAllResultSchemas(t, f.db)
	write(t, f.db, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES ('checked', 'fixture', 1) ON CONFLICT DO NOTHING")

	doc := read(t, f.reads(at(minute)), "/v1/work-types", schemaWorkTypes)
	items, _ := workTypeItems(t, doc)
	stages := list(t, items["research"]["stages"])
	deliver := stages[1].(object)["capacity"].(object)
	want(t, integer(t, deliver["cpu_tokens"]), 0)
	want(t, integer(t, deliver["mem_mib"]), 512)
}
