package acceptance_test

// Work-type declarations (validate_contracts.py check 4): every file in config/work-types/ passes its strict decoder
// (TestValidDocumentsDecodeAndRoundTrip) and the loader's graph rules below, which use the x-faro-* tables of
// work-type.v1. Spec: ADR-0003 §9; docs/work-types.md; FR-3.

import (
	"maps"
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
	outcomes := object(wt["x-faro-outcomes"])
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
		contract, _ := src["output_contract"].(string)
		producible, _ := stringList(outcomes[contract])
		if !slices.Contains(producible, on) {
			errs = append(errs, "edge "+from+"/"+on+": outcome not producible")
		}
	}
	byKindContract := object(wt["x-faro-output-contract-by-kind"])
	byKindParams := object(wt["x-faro-params-by-kind"])
	for _, sid := range slices.Sorted(maps.Keys(stages)) {
		s := stages[sid]
		contract, _ := s["output_contract"].(string)
		kind, _ := s["kind"].(string)
		producible, _ := stringList(outcomes[contract])
		for _, o := range producible {
			if !seen[edgeKey{sid, o}] {
				errs = append(errs, "stage "+sid+": no edge for "+o)
			}
		}
		allowed, _ := stringList(byKindContract[kind])
		if !slices.Contains(allowed, contract) {
			errs = append(errs, "stage "+sid+": contract "+contract+" not allowed for kind "+kind)
		}
		params, _ := stringList(byKindParams[kind])
		for p := range object(s["params"]) {
			if !slices.Contains(params, p) {
				errs = append(errs, "stage "+sid+": param "+p+" does not belong to kind "+kind)
			}
		}
		perms, _ := s["permissions"].([]any)
		override, _ := s["role_override"].(bool)
		if kind == "execute" {
			if s["role"] == nil || len(perms) == 0 {
				errs = append(errs, "stage "+sid+": agent stage without role or permissions")
			}
		} else if len(perms) > 0 || s["role"] != nil || override {
			errs = append(errs, "stage "+sid+": faro stage with permissions or role")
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
	terminal, _ := stringList(d["terminal_outcomes"])
	if !slices.Equal(slices.Sorted(slices.Values(terminal)), slices.Sorted(maps.Keys(ends))) {
		errs = append(errs, "terminal_outcomes differ from the reachable ends")
	}
	workspace := object(d["workspace"])
	aliases, _ := dig(d, "intake", "aliases").([]any)
	for _, a := range aliases {
		repos, _ := object(a)["repos"].(string)
		if workspace[repos] == nil {
			name, _ := object(a)["name"].(string)
			errs = append(errs, "alias "+name+": repo count "+repos+" not allowed by workspace")
		}
	}
	if name, _ := d["name"].(string); fname != name+".json" {
		errs = append(errs, "file name != name "+name)
	}
	return errs
}

// TestWorkTypeGraphRules: every declaration's stage graph is sound (one target per edge, every producible outcome
// routed, contracts and params allowed for the stage kind, agent stages with role and permissions, every stage
// reachable, terminal outcomes = reachable ends, aliases allowed by the workspace, file name = name), and alias names
// are unique across declarations. Spec: validate_contracts.py check 4; ADR-0003 §9; docs/work-types.md.
func TestWorkTypeGraphRules(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v1.json"])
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
		t.Errorf("aliases = %v; want the research aliases (docs/phase-3-slice.md)", slices.Sorted(maps.Keys(aliasOwner)))
	}
}

// TestWorkTypeGraphRulesBite feeds the rules broken copies of the research declaration, so the port above cannot
// pass vacuously. Spec: validate_contracts.py check 4.
func TestWorkTypeGraphRulesBite(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v1.json"])
	good := object(mustReadJSONFile(t, filepath.Join(workTypesDir, "research.json")))
	if errs := workTypeErrors(wt, good, "research.json"); len(errs) > 0 {
		t.Fatalf("research.json fails the rules: %v", errs)
	}
	breakers := map[string]func(d map[string]any){
		"entry not a stage": func(d map[string]any) { d["entry"] = "nope" },
		"edge dropped":      func(d map[string]any) { d["edges"] = d["edges"].([]any)[1:] },
		"file name":         func(d map[string]any) { d["name"] = "other" },
		"terminal outcomes": func(d map[string]any) { d["terminal_outcomes"] = []any{"x"} },
	}
	for what, brk := range breakers {
		d := object(deepCopy(good))
		brk(d)
		if len(workTypeErrors(wt, d, "research.json")) == 0 {
			t.Errorf("the rules accept a declaration with %s", what)
		}
	}
}
