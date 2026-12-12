package step3_test

// gateKinds is the one reader of gate.v1 x-faro-gate-kinds in these tests: option pairing and the agent default are
// structured members of the table, nothing is read from `note` text and no `<…>` sentinel names a member (README
// rule 5, "x-faro-gate-kinds shape").

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

// gkOption is one fixed option of a gate kind, in contract order.
type gkOption struct {
	id, effect, label string
	requires          []string
}

// gkSpec is one gate kind of x-faro-gate-kinds.
type gkSpec struct {
	agentDefault bool
	deflt        string // "" when agentDefault
	agentEffect  string // "" when the kind takes no agent options
	options      []gkOption
}

// orderedKeys returns the member names of a JSON object in document order.
func orderedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not a JSON object: %s", raw)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func rawMembers(t *testing.T, raw json.RawMessage, what string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s is not an object: %v", what, err)
	}
	return m
}

// gateKinds reads x-faro-gate-kinds by its structured members only (no note text, no sentinels) and fails the test
// when a required member is missing or has the wrong type.
func gateKinds(t *testing.T) map[string]gkSpec {
	t.Helper()
	file := rawMembers(t, readFile(t, filepath.Join(contractsDir, "gate.v1.json")), "gate.v1.json")
	kinds := rawMembers(t, file["x-faro-gate-kinds"], "x-faro-gate-kinds")
	out := map[string]gkSpec{}
	for kind, raw := range kinds {
		m := rawMembers(t, raw, kind)
		var spec gkSpec
		if err := json.Unmarshal(m["agent_default"], &spec.agentDefault); err != nil || m["agent_default"] == nil {
			t.Fatalf("x-faro-gate-kinds.%s.agent_default must be a boolean (R4-1): %v", kind, err)
		}
		if d, ok := m["default"]; ok {
			if err := json.Unmarshal(d, &spec.deflt); err != nil {
				t.Fatalf("x-faro-gate-kinds.%s.default must be an option id: %v", kind, err)
			}
		}
		if a, ok := m["agent_options"]; ok {
			var ao struct {
				Effect string `json:"effect"`
			}
			if err := json.Unmarshal(a, &ao); err != nil || ao.Effect == "" {
				t.Fatalf("x-faro-gate-kinds.%s.agent_options.effect: %v", kind, err)
			}
			spec.agentEffect = ao.Effect
		}
		opts := rawMembers(t, m["options"], kind+".options")
		for _, id := range orderedKeys(t, m["options"]) {
			var o struct {
				Effect   string   `json:"effect"`
				Label    string   `json:"label"`
				Requires []string `json:"requires"`
			}
			if err := json.Unmarshal(opts[id], &o); err != nil {
				t.Fatalf("x-faro-gate-kinds.%s.options.%s: %v", kind, id, err)
			}
			spec.options = append(spec.options, gkOption{id: id, effect: o.Effect, label: o.Label, requires: o.Requires})
		}
		out[kind] = spec
	}
	return out
}
