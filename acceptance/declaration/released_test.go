package declaration_test

import (
	"encoding/json"
	"os"
	"strconv"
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

// A declaration frozen under acceptance/internal/shipped/released for the tasks pinned to it, loaded with the result
// schemas it names, has the digest testdata/released.json records for it: the bundle the host database applied.
// dev.repo v10 (task 9767), v11 (task 9877), v12 (task 20166) and v13 (task 17744) are recorded: v11 changes v10's
// implement text, v12 adds the protected handoff, v13 the design stage and v14 (task 22724) rewords the guidance that
// named a status file, so a task submitted on any of them keeps its graph.
func TestAFrozenDeclarationKeepsItsReleasedDigest(t *testing.T) {
	raw, err := os.ReadFile("testdata/released.json")
	must(t, err)
	var released []contract.WorkTypeRef
	must(t, json.Unmarshal(raw, &released))
	const name = "dev.repo"
	for _, version := range []int{10, 11, 12, 13} {
		decls, err := worktype.Load(shipped.AllWorkTypesReleased(t, name, version))
		must(t, err)
		got := named(t, decls, name)
		equal(t, "version", got.Ref.Version, version)
		recorded := false
		for _, r := range released {
			if r.Name == name && r.Version == version {
				equal(t, "dev.repo v"+strconv.Itoa(version)+" digest", got.Ref.SHA256, r.SHA256)
				recorded = true
			}
		}
		if !recorded {
			t.Errorf("testdata/released.json does not record %s v%d", name, version)
		}
	}
}
