package acceptance_test

// Review 0005 R1-6: the kind → payload table of ADR-0003 §5 is computed from the schemas, not typed by hand.

import (
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

// TestPayloadRegistryEqualsSchemaKinds: for event.v1 and command.v1, three sets computed from the files are equal:
// the `kind` enum (dots as underscores), the `$defs/payload` defs, and the registered payload keys. Each available
// payload example decodes into its own type. Every file of contract/decode that names a payload kind (the literal
// "stage_run_ended") is generated (`// Code generated ... DO NOT EDIT.`), so a wrong type argument cannot be typed
// by hand. Spec: review 0005 R1-6; ADR-0003 §5 (generated kind → type table).
func TestPayloadRegistryEqualsSchemaKinds(t *testing.T) {
	schemas := loadSchemas(t)
	for _, file := range []string{"event.v1.json", "command.v1.json"} {
		stem := faroIDPrefix + strings.TrimSuffix(file, ".json")
		kinds, _ := stringList(dig(schemas[file], "$defs", "kind", "enum"))
		var fromEnum, fromDefs, fromRegistry []string
		for _, k := range kinds {
			fromEnum = append(fromEnum, strings.ReplaceAll(k, ".", "_"))
		}
		for k := range object(dig(schemas[file], "$defs", "payload")) {
			fromDefs = append(fromDefs, k)
		}
		prefix := stem + "#/$defs/payload/"
		for key := range decode.Decoders {
			if strings.HasPrefix(key, prefix) {
				fromRegistry = append(fromRegistry, strings.TrimPrefix(key, prefix))
			}
		}
		slices.Sort(fromEnum)
		slices.Sort(fromDefs)
		slices.Sort(fromRegistry)
		if len(fromEnum) == 0 || !slices.Equal(fromEnum, fromDefs) {
			t.Errorf("%s: kind enum %v != payload defs %v", file, fromEnum, fromDefs)
		}
		if !slices.Equal(fromRegistry, fromDefs) {
			t.Errorf("%s: registered payload keys %v != payload defs %v", file, fromRegistry, fromDefs)
		}
	}
	typeOf := map[reflect.Type]string{}
	for _, ex := range loadExamples(t) {
		if !ex.valid || (ex.schema != "faro/event.v1" && ex.schema != "faro/command.v1") {
			continue
		}
		kind, _ := dig(ex.instance, "kind").(string)
		key := ex.schema + "#/$defs/payload/" + strings.ReplaceAll(kind, ".", "_")
		dec, ok := decode.Decoders[key]
		if !ok {
			continue
		}
		v, err := dec(mustMarshal(t, dig(ex.instance, "payload")))
		if err != nil || v == nil {
			continue // TestPayloadsDecodeByKind reports it
		}
		rt := derefType(reflect.TypeOf(v))
		if prev, seen := typeOf[rt]; seen && prev != key {
			t.Errorf("payloads %s and %s decode into the same type %s", prev, key, rt)
		}
		typeOf[rt] = key
	}
	if len(typeOf) < 10 {
		t.Errorf("only %d payload kinds decoded from examples", len(typeOf))
	}
	for rel, f := range goFiles(t, "contract/decode", false) {
		names := false
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "stage_run_ended") {
				names = true
			}
			return true
		})
		if names && !isGeneratedFile(t, rel) {
			t.Errorf("%s names payload kinds by hand; generate the kind → payload table from the schemas", rel)
		}
	}
}

// isGeneratedFile reports whether a repo file carries the standard generated-code line before its package clause.
func isGeneratedFile(t *testing.T, rel string) bool {
	t.Helper()
	for line := range strings.SplitSeq(string(readRepoFile(t, rel)), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if strings.HasPrefix(line, "// Code generated ") && strings.HasSuffix(line, " DO NOT EDIT.") {
			return true
		}
	}
	return false
}
