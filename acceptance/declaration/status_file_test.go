package declaration_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/worktype"
)

// A repository holds target state only (task 22724): it keeps no status file, so no stage of the shipped dev.repo
// tells its agent about one, not even to forbid writing it; found work goes in the result's found list alone.
// dev.repo v14 rewords the guidance of v13, which stays frozen with its recorded digest (released_test.go).
func TestShippedDevRepoGuidanceNamesNoStatusFile(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	dev := named(t, decls, "dev.repo")
	if dev.Ref.Version < 14 {
		t.Fatalf("version = %d, want at least 14 (v13 stays frozen)", dev.Ref.Version)
	}
	agents := 0
	for _, s := range dev.Decl.Stages {
		if s.Agent == nil {
			continue
		}
		agents++
		if strings.Contains(s.Agent.Guidance, "status.md") {
			t.Errorf("stage %s's guidance names a status file: %q", s.ID, s.Agent.Guidance)
		}
	}
	if agents == 0 {
		t.Fatal("the shipped dev.repo has no agent stage")
	}
}
