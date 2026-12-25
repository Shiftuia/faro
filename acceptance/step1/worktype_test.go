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
	edges, _ := d["edges"].([]any)
	outcomes := producible(stages, edges)
	type edgeKey struct{ from, on string }
	seen := map[edgeKey]bool{}
	nexts := map[string][]string{}
	ends := map[string]bool{}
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
		if !slices.Contains(outcomes[from], on) {
			errs = append(errs, "edge "+from+"/"+on+": outcome not producible")
		}
		if handoff, _ := em["protected_return"].(bool); handoff != (on == "protected_edit" || on == "conflict_protected") {
			errs = append(errs, "edge "+from+"/"+on+": protected_return exactly on protected_edit and conflict_protected")
		}
	}
	owned := object(wt["x-faro-stage-objects"])
	var subObjects []string
	for kind, sub := range owned {
		if name, ok := sub.(string); ok && kind != "description" {
			subObjects = append(subObjects, name)
		}
	}
	allCounts, _ := stringList(dig(wt, "$defs", "repo_count", "enum"))
	repoCounts, _ := stringList(dig(d, "intake", "repos"))
	for _, sid := range slices.Sorted(maps.Keys(stages)) {
		s := stages[sid]
		contract := stageContract(s)
		kind, _ := s["kind"].(string)
		for _, o := range outcomes[sid] {
			if !seen[edgeKey{sid, o}] {
				errs = append(errs, "stage "+sid+": no edge for "+o)
			}
		}
		if outcomes[sid] == nil {
			errs = append(errs, "stage "+sid+": contract "+contract+" names no outcomes")
		}
		own, _ := owned[kind].(string)
		for _, sub := range subObjects {
			if (s[sub] != nil) != (sub == own) {
				errs = append(errs, "stage "+sid+": kind "+kind+" owns "+own+", not "+sub)
			}
		}
		if agent, ok := s["agent"].(map[string]any); ok {
			workspace := object(agent["workspace"])
			for _, count := range allCounts {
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

// stageContract is the contract a stage's outcomes come from: an execute stage's agent result schema, a deliver
// stage's delivery.v2, a check stage's result.check.v1, an integrate stage's result.integrate.v5.
func stageContract(s map[string]any) string {
	switch s["kind"] {
	case "deliver":
		return "faro/delivery.v2"
	case "check":
		return "faro/result.check.v1"
	case "integrate":
		return "faro/result.integrate.v5"
	}
	agent, _ := s["agent"].(map[string]any)
	id, _ := agent["result_schema"].(string)
	return id
}

// producible maps each stage to the outcomes an edge from it may and must name: its contract's routing keys, an
// integrate stage's conflict_protected only when an edge declaring protected_return routes it, protected_edit
// besides on an execute stage one of whose outcome rules declares protected_edit return (task 20166), and a human
// stage's advance option ids from gate.v1 x-faro-gate-kinds. A stage whose contract names no outcomes maps to nil.
func producible(stages map[string]map[string]any, edges []any) map[string][]string {
	byContract := stageOutcomes(stages)
	gateAdvance := gateAdvanceOptions()
	routed := map[string]bool{}
	for _, e := range edges {
		em := object(e)
		if handoff, _ := em["protected_return"].(bool); handoff {
			from, _ := em["from"].(string)
			routed[from] = true
		}
	}
	out := map[string][]string{}
	for sid, s := range stages {
		if s["kind"] == "human" {
			if gate, ok := object(s["human"])["gate"].(string); ok {
				if adv := gateAdvance[gate]; len(adv) > 0 {
					out[sid] = adv
				}
			}
			continue
		}
		keys := byContract[stageContract(s)]
		if keys == nil {
			continue
		}
		var own []string
		for _, k := range keys {
			if k != "conflict_protected" || routed[sid] {
				own = append(own, k)
			}
		}
		rules, _ := dig(s, "agent", "outcomes").(map[string]any)
		for _, r := range rules {
			if object(r)["protected_edit"] == "return" {
				own = append(own, "protected_edit")
				break
			}
		}
		out[sid] = own
	}
	return out
}

// gateAdvanceOptions maps each gate kind of contracts/gate.v1.json x-faro-gate-kinds to its sorted advance option ids.
func gateAdvanceOptions() map[string][]string {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "gate.v1.json"))
	if err != nil {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := map[string][]string{}
	for kind, rawEntry := range object(doc["x-faro-gate-kinds"]) {
		var adv []string
		for optID, rawOpt := range object(object(rawEntry)["options"]) {
			if object(rawOpt)["effect"] == "advance" {
				adv = append(adv, optID)
			}
		}
		slices.Sort(adv)
		out[kind] = adv
	}
	return out
}

// stageOutcomes maps each output contract the stages name to its routing keys, the status enum of its schema: an
// execute stage's result schema from config/work-types/schemas/<id minus faro/>.json, every other kind's from
// contracts/. A contract with no such file maps to nil.
func stageOutcomes(stages map[string]map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, s := range stages {
		id := stageContract(s)
		name, ok := strings.CutPrefix(id, "faro/")
		if !ok {
			continue
		}
		path := filepath.Join(contractsDir, name+".json")
		if s["kind"] == "execute" {
			path = filepath.Join(workTypesDir, "schemas", name+".json")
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
	if len(aliasOwner) == 0 {
		t.Error("no declaration names an alias; the scan is broken")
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

// TestWorkTypeGraphRulesBiteIntegrate: an integrate stage's outcomes come from result.integrate.v5 (landed, skipped,
// conflict, unchecked; task 48775 retired failed), so a declaration that leaves one of them unrouted, or routes one it
// cannot produce, is refused; conflict_protected is routed only by
// an edge declaring protected_return, and needs none without it.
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
	if errs := workTypeErrors(wt, decl("landed", "skipped", "conflict", "unchecked"), "x.json"); len(errs) > 0 {
		t.Fatalf("an integrate stage routing its four outcomes fails the rules: %v", errs)
	}
	handoff := decl("landed", "skipped", "conflict", "unchecked", "conflict_protected")
	handoff["edges"].([]any)[4].(map[string]any)["protected_return"] = true
	if errs := workTypeErrors(wt, handoff, "x.json"); len(errs) > 0 {
		t.Fatalf("an integrate stage handing conflict_protected on fails the rules: %v", errs)
	}
	for what, d := range map[string]map[string]any{
		"conflict unrouted":                           decl("landed", "skipped", "unchecked"),
		"unchecked unrouted":                          decl("landed", "skipped", "conflict"),
		"an unproducible route":                       decl("landed", "skipped", "conflict", "unchecked", "passed"),
		"the retired failed routed":                   decl("landed", "skipped", "conflict", "unchecked", "failed"),
		"conflict_protected without protected_return": decl("landed", "skipped", "conflict", "unchecked", "conflict_protected"),
	} {
		if len(workTypeErrors(wt, d, "x.json")) == 0 {
			t.Errorf("the rules accept an integrate stage with %s", what)
		}
	}
}

// TestWorkTypeGraphRulesBiteHuman: a human stage's outcomes are its gate kind's advance options (done for action),
// so leaving done unrouted or routing an option without effect advance is refused.
func TestWorkTypeGraphRulesBiteHuman(t *testing.T) {
	wt := object(loadSchemas(t)["work-type.v2.json"])
	decl := func(gate string, ons ...string) map[string]any {
		stage := map[string]any{"id": "act", "kind": "human", "human": map[string]any{"gate": gate}}
		var edges []any
		for _, on := range ons {
			edges = append(edges, map[string]any{"from": "act", "on": on, "to": map[string]any{"stage": nil, "gate": nil, "end": "done"}})
		}
		return map[string]any{"name": "x", "entry": "act", "gate_kinds": []any{gate}, "stages": []any{stage}, "edges": edges,
			"terminal_outcomes": []any{"done"}}
	}
	if errs := workTypeErrors(wt, decl("action", "done"), "x.json"); len(errs) > 0 {
		t.Fatalf("a human stage routing its advance option fails the rules: %v", errs)
	}
	for what, d := range map[string]map[string]any{
		"advance option unrouted":   decl("action"),
		"non-advance option routed": decl("action", "done", "discuss"),
		"gate kind without advance": decl("failure", "done"),
	} {
		if len(workTypeErrors(wt, d, "x.json")) == 0 {
			t.Errorf("the rules accept a human stage with %s", what)
		}
	}
}
