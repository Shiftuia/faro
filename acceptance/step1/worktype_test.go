package acceptance_test

// Work-type declarations (validate_contracts.py check 4): every file in config/work-types/ passes its strict decoder
// (TestValidDocumentsDecodeAndRoundTrip) and the loader's graph rules below, which use the x-faro-* tables of
// work-type.v2 and, for a stage's outcomes, the status enum of the result schema it names.

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func strOrNil(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// workTypeErrors ports check_work_type of validate_contracts.py.
func workTypeErrors(wt map[string]any, d map[string]any, fname string) []string {
	var errs []string
	stagesList, _ := d["stages"].([]any)
	stages := map[string]map[string]any{}
	for _, s := range stagesList {
		id, _ := object(s)["id"].(string)
		stages[id] = object(s)
	}
	if len(stages) != len(stagesList) {
		errs = append(errs, "duplicate stage id")
	}
	entry, _ := d["entry"].(string)
	if stages[entry] == nil {
		errs = append(errs, "entry is not a stage")
	}
	gateKinds, _ := stringList(d["gate_kinds"])
	outcomes := stageOutcomes(stages)
	type edgeKey struct{ from, on string }
	seen := map[edgeKey]bool{}
	nexts := map[string][]string{}
	ends := map[string]bool{}
	edges, _ := d["edges"].([]any)
	for _, e := range edges {
		em := object(e)
		from, _ := em["from"].(string)
		on, _ := em["on"].(string)
		to := object(em["to"])
		nonNull := 0
		for _, v := range to {
			if v != nil {
				nonNull++
			}
		}
		if nonNull != 1 {
			errs = append(errs, "edge "+from+"/"+on+": exactly one of stage, gate, end")
		}
		src := stages[from]
		if src == nil {
			errs = append(errs, "edge from unknown stage "+from)
			continue
		}
		if seen[edgeKey{from, on}] {
			errs = append(errs, "duplicate edge "+from+"/"+on)
		}
		seen[edgeKey{from, on}] = true
		if s, ok := strOrNil(to["stage"]); ok {
			if stages[s] == nil {
				errs = append(errs, "edge to unknown stage "+s)
			}
			nexts[from] = append(nexts[from], s)
		}
		if g, ok := strOrNil(to["gate"]); ok && !slices.Contains(gateKinds, g) {
			errs = append(errs, "edge to gate "+g+" not in gate_kinds")
		}
		if end, ok := strOrNil(to["end"]); ok {
			ends[end] = true
		}
		// A bounded edge past its bound may end the task instead of opening a gate (dev.repo v9's every bound).
		if exhausted, ok := em["exhausted"].(map[string]any); ok {
			if end, ok := strOrNil(exhausted["end"]); ok {
				ends[end] = true
			}
		}
		if !slices.Contains(outcomes[stageContract(src)], on) {
			errs = append(errs, "edge "+from+"/"+on+": outcome not producible")
		}
	}
	owned := object(wt["x-faro-stage-objects"])
	repoCounts, _ := stringList(dig(d, "intake", "repos"))
	for _, sid := range slices.Sorted(maps.Keys(stages)) {
		s := stages[sid]
		contract := stageContract(s)
		kind, _ := s["kind"].(string)
		for _, o := range outcomes[contract] {
			if !seen[edgeKey{sid, o}] {
				errs = append(errs, "stage "+sid+": no edge for "+o)
			}
		}
		if outcomes[contract] == nil {
			errs = append(errs, "stage "+sid+": contract "+contract+" names no outcomes")
		}
		own, _ := owned[kind].(string)
		for _, sub := range []string{"agent", "deliver", "check", "integrate"} {
			if (s[sub] != nil) != (sub == own) {
				errs = append(errs, "stage "+sid+": kind "+kind+" owns "+own+", not "+sub)
			}
		}
		if agent, ok := s["agent"].(map[string]any); ok {
			workspace := object(agent["workspace"])
			for _, count := range []string{"zero", "one", "many"} {
				if (workspace[count] != nil) != slices.Contains(repoCounts, count) {
					errs = append(errs, "stage "+sid+": workspace slot "+count+" disagrees with intake.repos")
				}
			}
		}
	}
	reach := map[string]bool{}
	todo := []string{entry}
	for len(todo) > 0 {
		x := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !reach[x] {
			reach[x] = true
			todo = append(todo, nexts[x]...)
		}
	}
	for sid := range stages {
		if !reach[sid] {
			errs = append(errs, "unreachable stage "+sid)
		}
	}
	// An ends_on_failure class ends the task done(failed) with no edge, so failed is then a reachable end; limit is
	// a wait and never ends a task.
	if failures, _ := stringList(d["ends_on_failure"]); len(failures) > 0 {
		ends["failed"] = true
		if slices.Contains(failures, "limit") {
			errs = append(errs, "ends_on_failure lists limit")
		}
	}
	terminal, _ := stringList(d["terminal_outcomes"])
	if !slices.Equal(slices.Sorted(slices.Values(terminal)), slices.Sorted(maps.Keys(ends))) {
		errs = append(errs, "terminal_outcomes differ from the reachable ends")
	}
	aliases, _ := dig(d, "intake", "aliases").([]any)
	for _, a := range aliases {
		repos, _ := object(a)["repos"].(string)
		if !slices.Contains(repoCounts, repos) {
			name, _ := object(a)["name"].(string)
			errs = append(errs, "alias "+name+": repo count "+repos+" not taken by intake")
		}
	}
	if name, _ := d["name"].(string); fname != name+".json" {
		errs = append(errs, "file name != name "+name)
	}
	return errs
}

// checkOutcomes stands for the fixed outcomes of a check stage (work-type.v2 loader rules), which no contract file
// holds yet.
const checkOutcomes = "check: passed, failed"

// stageContract is the contract a stage's outcomes come from: an execute stage's agent result schema, a deliver
// stage's delivery.v2, a check stage's fixed pair, an integrate stage's result.integrate.v2.
func stageContract(s map[string]any) string {
	switch s["kind"] {
	case "deliver":
		return "faro/delivery.v2"
	case "check":
		return checkOutcomes
	case "integrate":
		return "faro/result.integrate.v2"
	}
	agent, _ := s["agent"].(map[string]any)
	id, _ := agent["result_schema"].(string)
	return id
}

// stageOutcomes maps each output contract the stages name to its routing keys: Faro's delivery.v2 and
// result.integrate.v2 from contracts/, an execute stage's result schema from config/work-types/schemas/<id minus faro/>.json. A contract with no such
// file maps to nil.
func stageOutcomes(stages map[string]map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, s := range stages {
		id := stageContract(s)
		if id == checkOutcomes {
			out[id] = []string{"passed", "failed"}
			continue
		}
		name, ok := strings.CutPrefix(id, "faro/")
		if !ok {
			continue
		}
		path := filepath.Join(workTypesDir, "schemas", name+".json")
		if id == "faro/delivery.v2" || id == "faro/result.integrate.v2" {
			path = filepath.Join(contractsDir, name+".json")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		status := object(dig(doc, "properties", "status"))
		if ref, _ := status["$ref"].(string); strings.HasPrefix(ref, "#/$defs/") {
			status = object(dig(doc, "$defs", strings.TrimPrefix(ref, "#/$defs/")))
		}
		out[id], _ = stringList(status["enum"])
	}
	return out
}

// TestWorkTypeGraphRules: every declaration's stage graph is sound (one target per edge, every producible outcome
// routed, each stage holding exactly its kind's sub-object, workspace slots matching intake.repos, every stage
// reachable, terminal outcomes = reachable ends plus failed exactly when ends_on_failure lists a class, which is never
// limit, aliases naming counts intake takes, file name = name), and alias names
// are unique across declarations.
func TestWorkTypeGraphRules(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v2.json"])
	aliasOwner := map[string]string{}
	for _, name := range workTypeFiles(t) {
		d := object(mustReadJSONFile(t, filepath.Join(workTypesDir, name)))
		for _, e := range workTypeErrors(wt, d, name) {
			t.Errorf("config/work-types/%s: %s", name, e)
		}
		aliases, _ := dig(d, "intake", "aliases").([]any)
		for _, a := range aliases {
			alias, _ := object(a)["name"].(string)
			if prev, dup := aliasOwner[alias]; dup {
				t.Errorf("alias %s is in %s and %s", alias, prev, name)
			}
			aliasOwner[alias] = name
		}
	}
	if len(aliasOwner) == 0 || !strings.HasPrefix(slices.Sorted(maps.Keys(aliasOwner))[0], "research") {
		t.Errorf("aliases = %v; want the research aliases (docs/SPEC.md §3)", slices.Sorted(maps.Keys(aliasOwner)))
	}
}

// TestWorkTypeGraphRulesBite feeds the rules broken copies of the research declaration, so the port above cannot
// pass vacuously.
func TestWorkTypeGraphRulesBite(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v2.json"])
	good := object(mustReadJSONFile(t, filepath.Join(workTypesDir, "research.json")))
	if errs := workTypeErrors(wt, good, "research.json"); len(errs) > 0 {
		t.Fatalf("research.json fails the rules: %v", errs)
	}
	breakers := map[string]func(d map[string]any){
		"entry not a stage": func(d map[string]any) { d["entry"] = "nope" },
		"edge dropped":      func(d map[string]any) { d["edges"] = d["edges"].([]any)[1:] },
		"file name":         func(d map[string]any) { d["name"] = "other" },
		"terminal outcomes": func(d map[string]any) { d["terminal_outcomes"] = []any{"x"} },
		"ends_on_failure without the failed end": func(d map[string]any) {
			d["ends_on_failure"] = []any{"invalid_output"}
		},
	}
	for what, brk := range breakers {
		d := object(deepCopy(good))
		brk(d)
		if len(workTypeErrors(wt, d, "research.json")) == 0 {
			t.Errorf("the rules accept a declaration with %s", what)
		}
	}
}

// TestWorkTypeGraphRulesBiteIntegrate: an integrate stage's outcomes come from result.integrate.v2, so a declaration
// that leaves one of them unrouted, or routes one it cannot produce, is refused.
func TestWorkTypeGraphRulesBiteIntegrate(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v2.json"])
	stage := map[string]any{"id": "integrate", "kind": "integrate", "integrate": map[string]any{"params": map[string]any{}}}
	edge := func(on string) any {
		return map[string]any{"from": "integrate", "on": on, "to": map[string]any{"stage": nil, "gate": nil, "end": "done"}}
	}
	decl := func(ons ...string) map[string]any {
		var edges []any
		for _, on := range ons {
			edges = append(edges, edge(on))
		}
		return map[string]any{"name": "x", "entry": "integrate", "stages": []any{stage}, "edges": edges,
			"terminal_outcomes": []any{"done"}}
	}
	if errs := workTypeErrors(wt, decl("landed", "skipped", "conflict", "failed"), "x.json"); len(errs) > 0 {
		t.Fatalf("an integrate stage routing its four outcomes fails the rules: %v", errs)
	}
	for what, d := range map[string]map[string]any{
		"conflict unrouted":     decl("landed", "skipped", "failed"),
		"an unproducible route": decl("landed", "skipped", "conflict", "failed", "passed"),
	} {
		if len(workTypeErrors(wt, d, "x.json")) == 0 {
			t.Errorf("the rules accept an integrate stage with %s", what)
		}
	}
}
