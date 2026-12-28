package declaration_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// A database keeps every declaration it applied under its (name, version), so a released bundle never changes
// under the same pair: a shipped declaration whose bundle differs from the released one takes a new version.
// testdata/released.json lists every bundle a tagged release shipped.
func TestShippedDeclarationsKeepTheirReleasedDigests(t *testing.T) {
	raw, err := os.ReadFile("testdata/released.json")
	must(t, err)
	var released []contract.WorkTypeRef
	must(t, json.Unmarshal(raw, &released))
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	if len(decls) == 0 {
		t.Fatal("no shipped declaration loaded")
	}
	for _, d := range decls {
		for _, r := range released {
			if r.Name == d.Ref.Name && r.Version == d.Ref.Version && r.SHA256 != d.Ref.SHA256 {
				t.Errorf("shipped %s v%d has digest %s, released as %s: a changed declaration takes a new version",
					d.Ref.Name, d.Ref.Version, d.Ref.SHA256, r.SHA256)
			}
		}
	}
}

// The prompt's Check section says Faro runs the repository's check after the stage. Guidance that still told the agent
// to run it would contradict the section and spend the stage's wall budget on it, so no shipped agent stage does; the
// earlier versions stay frozen.
func TestShippedRepoTypesLeaveTheFullCheckToFaro(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for name, minimum := range map[contract.Key]int{"dev.repo": 22, "dev.repo-lite": 12} {
		d := named(t, decls, name)
		if d.Ref.Version < minimum {
			t.Errorf("%s version = %d, want at least %d", name, d.Ref.Version, minimum)
		}
		for _, s := range d.Decl.Stages {
			if s.Agent != nil && strings.Contains(strings.ToLower(s.Agent.Guidance), "run the repository's check") {
				t.Errorf("%s stage %s tells its agent to run the repository's check: %q", name, s.ID, s.Agent.Guidance)
			}
		}
	}
}
