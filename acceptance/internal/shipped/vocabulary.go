package shipped

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/worktype"
)

// ResultSchema is one result schema as the reference data registers it.
type ResultSchema struct {
	ID          string
	Origin      string // build: Faro's own, under contracts/; declaration: under config/work-types/schemas
	SHA256      string // of the schema file's canonical JSON bytes
	JSON        []byte
	RoutingKeys []string // the schema's status enum
}

// Vocabulary is the reference data the shipped contracts declare: for each reference table named by an
// x-faro-ref, the def's enum or x-faro-known values, every result schema output_contract knows and every
// shipped declaration's result schema.
type Vocabulary struct {
	Values  map[string][]string
	Schemas []ResultSchema
}

// BuildVocabulary reads the vocabulary from contracts/common.v1.json and contracts/event.v1.json, and the result
// schemas under config/work-types/schemas.
func BuildVocabulary(t testing.TB) Vocabulary {
	t.Helper()
	v := Vocabulary{Values: map[string][]string{}}
	var known []string
	for _, file := range []string{"common.v1.json", "event.v1.json"} {
		var doc struct {
			Defs map[string]struct {
				Ref   string   `json:"x-faro-ref"`
				Enum  []string `json:"enum"`
				Known []string `json:"x-faro-known"`
			} `json:"$defs"`
		}
		if err := json.Unmarshal(Read(t, "contracts/"+file), &doc); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for _, def := range doc.Defs {
			values := append(slices.Clone(def.Enum), def.Known...)
			switch def.Ref {
			case "":
			case "result_schemas":
				known = values
			case "result_routing_keys":
			default:
				v.Values[def.Ref] = values
			}
		}
	}
	if len(v.Values) == 0 || len(known) == 0 {
		t.Fatalf("contracts name %d reference tables and %d result schemas; want some of each", len(v.Values), len(known))
	}
	for _, id := range known {
		v.Schemas = append(v.Schemas, resultSchema(t, id, "contracts/", "build"))
	}
	for name := range Schemas(t) {
		id := "faro/" + strings.TrimSuffix(strings.TrimPrefix(name, schemasDir+"/"), ".json")
		v.Schemas = append(v.Schemas, resultSchema(t, id, "config/work-types/schemas/", "declaration"))
	}
	slices.SortFunc(v.Schemas, func(a, b ResultSchema) int { return strings.Compare(a.ID, b.ID) })
	return v
}

func resultSchema(t testing.TB, id, dir, origin string) ResultSchema {
	t.Helper()
	name, ok := strings.CutPrefix(id, "faro/")
	if !ok {
		t.Fatalf("result schema id %q has no faro/ prefix", id)
	}
	raw := Read(t, dir+name+".json")
	canonical, err := worktype.CanonicalJSON(raw)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	sum := sha256.Sum256(canonical)
	type enum struct {
		Ref  string   `json:"$ref"`
		Enum []string `json:"enum"`
	}
	var doc struct {
		Properties struct{ Status enum } `json:"properties"`
		Defs       map[string]enum       `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	keys := doc.Properties.Status.Enum
	if local, ok := strings.CutPrefix(doc.Properties.Status.Ref, "#/$defs/"); ok {
		keys = doc.Defs[local].Enum
	}
	if len(keys) == 0 {
		t.Fatalf("%s has no status enum", id)
	}
	return ResultSchema{ID: id, Origin: origin, SHA256: hex.EncodeToString(sum[:]), JSON: raw, RoutingKeys: keys}
}

// Execer is a database or transaction a fixture writes through.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// SeedVocabulary inserts the build vocabulary as reference rows with added_seq 1, for fixtures that write
// domain rows directly instead of letting the engine register them in config.applied. Rows already there
// are kept.
func SeedVocabulary(t testing.TB, db Execer) {
	t.Helper()
	v := BuildVocabulary(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("seed vocabulary: %s: %v", q, err)
		}
	}
	for table, values := range v.Values {
		for _, value := range values {
			exec("INSERT INTO "+table+" (value, origin, added_seq) VALUES (?, 'fixture', 1) ON CONFLICT DO NOTHING", value)
		}
	}
	for _, s := range v.Schemas {
		exec(`INSERT INTO result_schemas (id, sha256, schema_json, origin, added_seq) VALUES (?, ?, ?, 'fixture', 1)
			ON CONFLICT DO NOTHING`, s.ID, s.SHA256, string(s.JSON))
		for _, key := range s.RoutingKeys {
			exec("INSERT INTO result_routing_keys (schema_id, key) VALUES (?, ?) ON CONFLICT DO NOTHING", s.ID, key)
		}
	}
}

// SeedAllResultSchemas registers every shipped declaration's result schema, dev.repo-lite's included, for
// fixtures that write domain rows of every shipped work type. Rows already there are kept.
func SeedAllResultSchemas(t testing.TB, db Execer) {
	t.Helper()
	for name := range AllSchemas(t) {
		id := "faro/" + strings.TrimSuffix(strings.TrimPrefix(name, schemasDir+"/"), ".json")
		s := resultSchema(t, id, "config/work-types/schemas/", "declaration")
		if _, err := db.ExecContext(t.Context(), `INSERT INTO result_schemas (id, sha256, schema_json, origin, added_seq)
			VALUES (?, ?, ?, 'fixture', 1) ON CONFLICT DO NOTHING`, s.ID, s.SHA256, string(s.JSON)); err != nil {
			t.Fatalf("seed result schema %s: %v", s.ID, err)
		}
		for _, key := range s.RoutingKeys {
			if _, err := db.ExecContext(t.Context(), "INSERT INTO result_routing_keys (schema_id, key) VALUES (?, ?) ON CONFLICT DO NOTHING",
				s.ID, key); err != nil {
				t.Fatalf("seed routing key %s/%s: %v", s.ID, key, err)
			}
		}
	}
}
