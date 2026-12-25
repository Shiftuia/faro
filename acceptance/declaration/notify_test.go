package declaration_test

import (
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/worktype"
)

// Every shipped work type except quiet types (agent.run, whose tasks are a client's machine
// traffic, and owner.action, whose owner closes the gate directly) declares that its tasks notify
// on their end; a declaration that leaves notify_on_end out does not notify, and one that gives
// it a non-boolean value fails the load.
func TestShippedTypesNotifyOnEnd(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	if len(decls) == 0 {
		t.Fatal("no shipped declaration loaded")
	}
	for _, d := range decls {
		quiet := d.Ref.Name == "agent.run" || d.Ref.Name == "owner.action"
		equal(t, string(d.Ref.Name)+" notify_on_end", d.Decl.NotifyOnEnd, !quiet)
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
