package declaration_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contracts"
	"github.com/Shiftuia/faro/jcs"
	"github.com/Shiftuia/faro/worktype"
)

// A database registers every result schema it applied under its id, and startup refuses a build or a declaration
// that names a registered id with other bytes, descriptions included: a released result schema is frozen, and a
// change takes a new schema id (and its work type a new version). testdata/released-schemas.json records every
// result schema id faro has shipped with the digest the database registers for it (SHA-256 of the RFC 8785
// canonical form). The record lives here, not in a release tag, because faro's own check clones without tags; a
// schema joins it in the commit that adds it and its entry never changes.
const releasedSchemasFile = "testdata/released-schemas.json"

func releasedSchemas(t testing.TB) map[contract.OutputContract]contract.SHA256 {
	t.Helper()
	raw, err := os.ReadFile(releasedSchemasFile)
	must(t, err)
	var entries []struct {
		ID     contract.OutputContract `json:"id"`
		SHA256 contract.SHA256         `json:"sha256"`
	}
	must(t, json.Unmarshal(raw, &entries))
	out := make(map[contract.OutputContract]contract.SHA256, len(entries))
	for _, e := range entries {
		if !strings.HasPrefix(string(e.ID), "faro/") || len(e.SHA256) != sha256.Size*2 {
			t.Fatalf("%s: malformed entry %q %q", releasedSchemasFile, e.ID, e.SHA256)
		}
		if _, dup := out[e.ID]; dup {
			t.Fatalf("%s records %s twice", releasedSchemasFile, e.ID)
		}
		out[e.ID] = e.SHA256
	}
	return out
}

// shippedResultSchemas is every result schema this tree ships, keyed by id, with its bytes as committed: faro's own
// (contracts/, the ids contract.KnownResultSchemas names) and every one a shipped declaration names
// (config/work-types/schemas).
func shippedResultSchemas(t testing.TB) map[contract.OutputContract][]byte {
	t.Helper()
	out := make(map[contract.OutputContract][]byte)
	for _, s := range contract.KnownResultSchemas {
		raw, err := fs.ReadFile(contracts.Faro, strings.TrimPrefix(string(s.ID), "faro/")+".json")
		must(t, err)
		out[s.ID] = raw
	}
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for _, d := range decls {
		for _, s := range d.Schemas {
			if prev, dup := out[s.ID()]; dup && digest(t, prev) != digest(t, s.JSON()) {
				t.Errorf("result schema %s is shipped twice with other bytes", s.ID())
			}
			out[s.ID()] = s.JSON()
		}
	}
	return out
}

// digest is the digest the database registers for a result schema's bytes.
func digest(t testing.TB, raw []byte) contract.SHA256 {
	t.Helper()
	canonical, err := jcs.CanonicalJSON(raw)
	must(t, err)
	sum := sha256.Sum256(canonical)
	return contract.SHA256(hex.EncodeToString(sum[:]))
}

// frozenSchemaViolations names every shipped result schema that is unrecorded or differs from its recorded digest.
func frozenSchemaViolations(t testing.TB, released map[contract.OutputContract]contract.SHA256,
	schemas map[contract.OutputContract][]byte) []string {
	t.Helper()
	var out []string
	for _, id := range slices.Sorted(maps.Keys(schemas)) {
		got := digest(t, schemas[id])
		want, ok := released[id]
		switch {
		case !ok:
			out = append(out, string(id)+" is shipped but not in "+releasedSchemasFile+
				": record it with digest "+string(got)+" in the commit that adds it")
		case got != want:
			out = append(out, string(id)+" has digest "+string(got)+", released as "+string(want)+
				": a released result schema is frozen, descriptions included; a change takes a new schema id"+
				" and a new work-type version")
		}
	}
	return out
}

func TestShippedResultSchemasKeepTheirReleasedBytes(t *testing.T) {
	schemas := shippedResultSchemas(t)
	// Both sources are covered: faro's own schemas and the declarations'.
	if len(contract.KnownResultSchemas) == 0 {
		t.Fatal("faro ships no result schema of its own")
	}
	if len(schemas) == len(contract.KnownResultSchemas) {
		t.Fatal("no shipped declaration names a result schema")
	}
	for _, v := range frozenSchemaViolations(t, releasedSchemas(t), schemas) {
		t.Error(v)
	}
}

// The record compares the digest startup compares: for faro's own schemas the generated one, for a declaration's
// the loader's.
func TestTheRecordedDigestIsTheRegisteredOne(t *testing.T) {
	for _, s := range contract.KnownResultSchemas {
		raw, err := fs.ReadFile(contracts.Faro, strings.TrimPrefix(string(s.ID), "faro/")+".json")
		must(t, err)
		equal(t, string(s.ID)+" digest", digest(t, raw), s.SHA256)
	}
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for _, d := range decls {
		for _, s := range d.Schemas {
			equal(t, string(s.ID())+" digest", digest(t, s.JSON()), s.SHA256())
		}
	}
}

// The live defect of 2026-12-07: a description edited in place in faro/result.integrate.v1, here in one shipped
// schema. The check refuses it, and a schema no release recorded, naming each.
func TestTheFrozenSchemaCheckRefusesAnEditedDescriptionAndAnUnrecordedSchema(t *testing.T) {
	released := releasedSchemas(t)
	schemas := shippedResultSchemas(t)
	ids := slices.Sorted(maps.Keys(schemas))
	id, other := ids[0], ids[1]
	edited, n := strings.CutPrefix(string(schemas[id]), "{")
	if !n || !strings.Contains(edited, `"description": "`) {
		t.Fatalf("%s has no description to edit", id)
	}
	edited = "{" + strings.Replace(edited, `"description": "`, `"description": "Edited in place. `, 1)
	schemas[id] = []byte(edited)
	const added = contract.OutputContract("faro/result.added.v1")
	schemas[added] = schemas[other]

	got := frozenSchemaViolations(t, released, schemas)
	if len(got) != 2 || !slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, string(added)+" ") }) ||
		!slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, string(id)+" ") }) {
		t.Fatalf("violations = %q, want one naming %s and one naming %s", got, added, id)
	}
}
