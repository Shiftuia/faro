package results_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/jcs"
	"github.com/Shiftuia/faro/worktype"
)

// A declaration naming a result schema no file holds fails the load, naming the id; so does a schema file no
// declaration names, naming the file, and an unloadable schema fails every declaration's load. INV-3
func TestUnknownResultSchemaFailsTheLoad(t *testing.T) {
	files := second(t)
	t.Run("absent schema", func(t *testing.T) {
		alone := map[string][]byte{"triage.json": files["triage.json"]}
		if _, err := worktype.Load(alone); err == nil || !strings.Contains(err.Error(), triageID) {
			t.Fatalf("Load without %s = %v, want a refusal naming it", triageID, err)
		}
	})
	t.Run("misnamed schema", func(t *testing.T) {
		renamed := map[string][]byte{"triage.json": files["triage.json"], "schemas/result.triage.v9.json": files[triageSchema]}
		if _, err := worktype.Load(renamed); err == nil {
			t.Fatal("Load accepted a schema file named for another id")
		}
	})
	t.Run("unnamed schema", func(t *testing.T) {
		extra := shipped.WorkTypes(t)
		extra[triageSchema] = files[triageSchema]
		if _, err := worktype.Load(extra); err == nil || !strings.Contains(err.Error(), triageFile) {
			t.Fatalf("Load with a schema no declaration names = %v, want a refusal naming %s", err, triageFile)
		}
	})
	t.Run("unloadable schema", func(t *testing.T) {
		broken := maps.Clone(files)
		broken[triageSchema] = edited(t, files[triageSchema], func(d map[string]any) {
			object(t, object(t, d["properties"])["label"])["pattern"] = "^a"
		})
		if _, err := worktype.Load(broken); err == nil || !strings.Contains(err.Error(), triageFile) {
			t.Fatalf("Load with a refused schema = %v, want a refusal naming %s", err, triageFile)
		}
	})
}

// An execute stage's outcomes are its result schema's status enum: every one needs an edge, no edge may leave
// another, and a decision gate edge needs the schema to carry the envelope question. Nothing in Go names the
// triage schema or its keys.
func TestDeclarationOutcomesComeFromItsSchema(t *testing.T) {
	files := second(t)
	decls, err := worktype.Load(files)
	must(t, err)
	r, ok := decls[0].Graph.Result("sort")
	if !ok {
		t.Fatal("the triage graph holds no result schema for its sort stage")
	}
	equal(t, "result id", r.ID, contract.OutputContract(triageID))
	equal(t, "result sha256", string(r.SHA256), digest(t, files[triageSchema]))
	equal(t, "result carries the question", r.Question, true)
	if !slices.Equal(r.RoutingKeys, []contract.StageOutcome{"accepted", "rejected", "unclear"}) {
		t.Fatalf("routing keys %v, want the schema's status enum", r.RoutingKeys)
	}
	equal(t, "result schema bytes", r.Schema, string(files[triageSchema]))
	equal(t, "result wire", canonical(t, []byte(r.Wire)), canonical(t, parseTriage(t).Wire()))

	type edge = map[string]any
	to := func(stage, gate, end any) edge { return edge{"stage": stage, "gate": gate, "end": end} }
	edges := func(d map[string]any) []any { return d["edges"].([]any) }
	withoutQuestion := func(d map[string]any) {
		delete(object(t, d["properties"]), "question")
		d["required"] = slices.DeleteFunc(d["required"].([]any), func(v any) bool { return v == "question" })
	}
	for _, tc := range []struct {
		name         string
		declaration  func(map[string]any)
		schema       func(map[string]any)
		loads        bool
		errorMention string
	}{
		{name: "an outcome without an edge", errorMention: "unclear", declaration: func(d map[string]any) {
			d["edges"] = slices.DeleteFunc(edges(d), func(e any) bool { return e.(edge)["on"] == "unclear" })
		}},
		{name: "an edge from an outcome the schema lacks", errorMention: "maybe", declaration: func(d map[string]any) {
			d["edges"] = append(edges(d), edge{"from": "sort", "on": "maybe", "to": to(nil, nil, "rejected")})
		}},
		{name: "a decision edge without the question", errorMention: "sort", schema: withoutQuestion},
		{name: "no question and no decision edge", loads: true, schema: withoutQuestion, declaration: func(d map[string]any) {
			for _, e := range edges(d) {
				if e.(edge)["on"] == "unclear" {
					e.(edge)["to"] = to(nil, nil, "rejected")
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := maps.Clone(files)
			if tc.declaration != nil {
				changed["triage.json"] = edited(t, files["triage.json"], tc.declaration)
			}
			if tc.schema != nil {
				changed[triageSchema] = edited(t, files[triageSchema], tc.schema)
			}
			_, err := worktype.Load(changed)
			if tc.loads {
				must(t, err)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.errorMention) {
				t.Fatalf("Load = %v, want a refusal naming %s", err, tc.errorMention)
			}
		})
	}
}

// The pin covers the result schemas: the hash is the SHA-256 of the RFC 8785 form of
// {"declaration": D, "result_schemas": {id: sha256 of the schema's canonical form}}, so a schema edited under the
// same declaration bytes yields another pin.
func TestBundleHashCoversItsResultSchemas(t *testing.T) {
	files := second(t)
	bundle := func(declaration, schema []byte) contract.SHA256 {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"declaration":    json.RawMessage(declaration),
			"result_schemas": map[string]string{triageID: digest(t, schema)},
		})
		must(t, err)
		canonical, err := jcs.CanonicalJSON(raw)
		must(t, err)
		sum := sha256.Sum256(canonical)
		return contract.SHA256(hex.EncodeToString(sum[:]))
	}
	load := func(files map[string][]byte) worktype.Declaration {
		t.Helper()
		decls, err := worktype.Load(files)
		must(t, err)
		equal(t, "declarations", len(decls), 1)
		return decls[0]
	}

	before := load(files)
	equal(t, "bundle hash", before.Ref.SHA256, bundle(files["triage.json"], files[triageSchema]))
	equal(t, "schemas the declaration names", len(before.Schemas), 1)
	equal(t, "named schema", before.Schemas[0].ID(), contract.OutputContract(triageID))

	changed := maps.Clone(files)
	changed[triageSchema] = edited(t, files[triageSchema], func(d map[string]any) { d["description"] = "Another description." })
	after := load(changed)
	if after.Ref.SHA256 == before.Ref.SHA256 {
		t.Fatal("a changed result schema kept the declaration's pin")
	}
	equal(t, "bundle hash after the schema changed", after.Ref.SHA256, bundle(files["triage.json"], changed[triageSchema]))
	equal(t, "name", after.Ref.Name, before.Ref.Name)
	equal(t, "version", after.Ref.Version, before.Ref.Version)
}
