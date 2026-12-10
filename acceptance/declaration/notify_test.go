package declaration_test

import (
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// Every shipped work type but agent.run, whose tasks are a client's machine
// traffic, declares that its tasks notify on their end; a declaration that
// leaves notify_on_end out does not notify, and one that gives it a
// non-boolean value fails the load.
func TestShippedTypesNotifyOnEnd(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	names := map[contract.Key]bool{}
	for _, d := range decls {
		names[d.Ref.Name] = true
		equal(t, string(d.Ref.Name)+" notify_on_end", d.Decl.NotifyOnEnd, d.Ref.Name != "agent.run")
	}
	for _, name := range []contract.Key{"research", "dev.repo-lite", "dev.repo", "agent.run"} {
		if !names[name] {
			t.Errorf("%s is not shipped", name)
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
