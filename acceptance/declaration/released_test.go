package declaration_test

import (
	"encoding/json"
	"os"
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

// The guidance for checks that exceed a single command's timeout needs new declaration pins.
func TestShippedRepoTypesLoadWithNewCheckGuidanceVersions(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for name, minimum := range map[contract.Key]int{"dev.repo": 20, "dev.repo-lite": 11} {
		if got := named(t, decls, name).Ref.Version; got < minimum {
			t.Errorf("%s version = %d, want at least %d", name, got, minimum)
		}
	}
}
