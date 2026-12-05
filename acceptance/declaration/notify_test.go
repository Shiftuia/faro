package declaration_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// The shipped research and dev.repo-lite declare that their tasks notify on
// their end, each at a version above every one released under its name; a
// declaration that leaves notify_on_end out does not notify, and one that
// gives it a non-boolean value fails the load.
func TestShippedTypesNotifyOnEnd(t *testing.T) {
	raw, err := os.ReadFile("testdata/released.json")
	must(t, err)
	var released []contract.WorkTypeRef
	must(t, json.Unmarshal(raw, &released))
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for _, name := range []contract.Key{"research", "dev.repo-lite"} {
		var found *worktype.Declaration
		for i := range decls {
			if decls[i].Ref.Name == name {
				found = &decls[i]
			}
		}
		if found == nil {
			t.Fatalf("%s is not shipped", name)
		}
		equal(t, string(name)+" notify_on_end", found.Decl.NotifyOnEnd, true)
		for _, r := range released {
			if r.Name == name && r.Version >= found.Ref.Version {
				t.Errorf("shipped %s v%d is not above released v%d", name, found.Ref.Version, r.Version)
			}
		}
	}

	d := research(t)
	delete(d, "notify_on_end")
	without, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": encode(t, d)}))
	must(t, err)
	equal(t, "notify_on_end left out", without[0].Decl.NotifyOnEnd, false)
	d["notify_on_end"] = "yes"
	if _, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": encode(t, d)})); err == nil {
		t.Error("a string notify_on_end loaded")
	}
}
