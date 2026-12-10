package resultschema

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/jcs"
)

// MaxClientSchemaBytes bounds a client's result_schema in RFC 8785 form: the job carries it as a string
// (job.v1 agent_spec.result.output_schema) and an agent reads it as part of its wire schema.
const MaxClientSchemaBytes = 64 << 10

// CheckClientSchema decides whether raw, a task's result_schema, is an object node of the agent keyword profile.
// $schema and $id are annotations a client may send; they are dropped before the node is embedded, so a nested
// $id never changes how the envelope resolves. A property named "question" falls under the envelope's question
// rule (shortcut: a client cannot name one; lift it when a client needs it).
func CheckClientSchema(raw []byte) (map[string]any, error) {
	v, err := parseStrictJSON(raw)
	if err != nil {
		return nil, err
	}
	node, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("the root must be a JSON object")
	}
	if t, _ := node["type"].(string); t != "object" {
		return nil, errors.New(`the root type must be "object"`)
	}
	delete(node, "$schema")
	delete(node, "$id")
	if err := checkKeywordProfile(node, ""); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(node)
	if err != nil {
		return nil, err
	}
	if _, err := compile("client-result", canonical); err != nil {
		return nil, fmt.Errorf("not a valid JSON Schema: %w", err)
	}
	return node, nil
}

// ParseWithOutput is Parse of the envelope schema raw whose object branch of the root "output" member is the
// client's schema output: the one validation a client-result run takes, and the wire the agent is handed.
func ParseWithOutput(file string, raw, output []byte) (*Schema, error) {
	client, err := CheckClientSchema(output)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: result_schema: %w", file, err)
	}
	v, err := parseStrictJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	doc, _ := v.(map[string]any)
	props, _ := doc["properties"].(map[string]any)
	member, _ := props["output"].(map[string]any)
	branches, _ := member["anyOf"].([]any)
	replaced := false
	for i, b := range branches {
		if branch, _ := b.(map[string]any); branch["type"] == "object" {
			branches[i], replaced = client, true
		}
	}
	if !replaced {
		return nil, fmt.Errorf("resultschema: %s: no object branch of output to hold the client's schema", file)
	}
	merged, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	return Parse(file, merged)
}

// CanonicalClientSchema is a task's result_schema in RFC 8785 form: the string a job carries and the size
// MaxClientSchemaBytes bounds.
func CanonicalClientSchema(schema map[string]any) (string, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return "", err
	}
	canonical, err := jcs.CanonicalJSON(raw)
	return string(canonical), err
}
