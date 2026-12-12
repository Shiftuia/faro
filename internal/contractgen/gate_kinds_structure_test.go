package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The gate kinds table is read from x-faro-gate-kinds' structured members only: rewording a note changes nothing it
// yields, dropping a `requires` changes what it yields, and an unknown or ill-typed member fails the generation.
func TestGateKindsTableReadsStructuredMembersNotNotes(t *testing.T) {
	contractsDir := filepath.Join("..", "..", "contracts")
	schemas, err := loadFaroSchemas(contractsDir)
	if err != nil {
		t.Fatal(err)
	}
	gateRaw, err := os.ReadFile(filepath.Join(contractsDir, "gate.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	collect := func(edit func(kinds map[string]any)) ([]gateKindSpec, error) {
		edited := map[string]map[string]any{}
		for _, name := range []string{"common.v1.json", "gate.v1.json", "event.v1.json"} {
			edited[name] = cloneJSON(schemas[name]).(map[string]any)
		}
		edit(edited["gate.v1.json"]["x-faro-gate-kinds"].(map[string]any))
		return collectGateKindSpecs(edited, gateRaw)
	}
	kind := func(k map[string]any, name string) map[string]any { return k[name].(map[string]any) }
	option := func(k map[string]any, name, id string) map[string]any {
		return kind(k, name)["options"].(map[string]any)[id].(map[string]any)
	}
	base, err := collect(func(map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	reworded, err := collect(func(k map[string]any) {
		option(k, "failure", "extend_budget")["note"] = "never needs extend_budget_s; needs an amount"
		option(k, "failure", "retry")["note"] = "needs extend_budget_s"
	})
	if err != nil || !reflect.DeepEqual(reworded, base) {
		t.Errorf("rewording notes changed the table (err %v):\n%+v\nwant\n%+v", err, reworded, base)
	}
	dropped, err := collect(func(k map[string]any) { delete(option(k, "failure", "extend_budget"), "requires") })
	if err != nil || reflect.DeepEqual(dropped, base) {
		t.Errorf("dropping failure.options.extend_budget.requires left the table as it was (err %v)", err)
	}
	for name, edit := range map[string]func(k map[string]any){
		"kind member":          func(k map[string]any) { kind(k, "failure")["default_when"] = "always" },
		"requires value":       func(k map[string]any) { option(k, "failure", "extend_budget")["requires"] = []any{"budget"} },
		"agent_default string": func(k map[string]any) { kind(k, "decision")["agent_default"] = "yes" },
		"agent_options member": func(k map[string]any) { kind(k, "decision")["agent_options"].(map[string]any)["max"] = 3.0 },
	} {
		if _, err := collect(edit); err == nil {
			t.Errorf("an unknown or ill-typed %s in x-faro-gate-kinds generated a table", name)
		}
	}
}
