package step5_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// researchTypesDir writes the shipped research declaration, after edit changes its JSON, with the shipped result
// schemas into a fresh work_types_dir.
func researchTypesDir(t *testing.T, edit func(stages []any)) string {
	t.Helper()
	var decl map[string]any
	if err := json.Unmarshal(shipped.WorkType(t, "research"), &decl); err != nil {
		t.Fatal(err)
	}
	edit(decl["stages"].([]any))
	raw, err := json.Marshal(decl)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shipped.WriteWorkTypes(t, dir, shipped.WithSchemas(t, map[string][]byte{"research.json": raw}))
	return dir
}

func stageObject(stages []any, i int) map[string]any { return stages[i].(map[string]any) }

func agentObject(stages []any, i int) map[string]any {
	return stageObject(stages, i)["agent"].(map[string]any)
}

// A stage's capacity and image keys name config rows: a key no row holds, and an image row not pinned by digest,
// fail the load naming it, before anything could reach a start job. INV-3
func TestConfigRefusesUnknownCapacityOrImageKey(t *testing.T) {
	skills := t.TempDir()
	_, err := load(t, toml(t, skills))
	check(t, err)
	for _, tc := range []struct {
		name, mention string
		edit          func(stages []any)
		old, new      string
	}{
		{name: "unknown capacity", mention: "agent-build",
			edit: func(s []any) { stageObject(s, 0)["capacity"] = "agent-build" }},
		{name: "unknown deliver capacity", mention: "heavy",
			edit: func(s []any) { stageObject(s, 1)["capacity"] = "heavy" }},
		{name: "unknown image", mention: "agent-go",
			edit: func(s []any) { agentObject(s, 0)["image"] = "agent-go" }},
		{name: "image by tag", mention: "localhost/faro-agent:latest",
			old: `ref = "localhost/faro-agent@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"`,
			new: `ref = "localhost/faro-agent:latest"`},
		{name: "image digest too short", mention: "localhost/faro-agent@sha256:cccc",
			old: `ref = "localhost/faro-agent@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"`,
			new: `ref = "localhost/faro-agent@sha256:cccc"`},
		// Every row is checked, not only the rows a declaration names today: the next declaration naming it
		// would otherwise be the first to see the fault.
		{name: "unnamed image row by tag", mention: "localhost/faro-spare:latest",
			old: "[images.agent]", new: "[images.spare]\nref = \"localhost/faro-spare:latest\"\n\n[images.agent]"},
		{name: "image row key breaks the key rule", mention: "a b",
			old: "[images.agent]", new: "[images.\"a b\"]\nref = \"localhost/faro-agent@sha256:" +
				strings.Repeat("c", 64) + "\"\n\n[images.agent]"},
		{name: "capacity row key breaks the key rule", mention: "a b",
			old: "[capacity.agent]", new: "[capacity.\"a b\"]\ncpu_tokens = 1\nmem_mib = 512\n\n[capacity.agent]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := toml(t, skills)
			if tc.edit != nil {
				src = configTOML(t, skills, researchTypesDir(t, tc.edit))
			}
			if tc.old != "" {
				src = replace(t, src, tc.old, tc.new)
			}
			_, err := load(t, src)
			if err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
}

// A stage is granted exactly the permissions it declares, so each must lie within its role's ceiling: a ceiling
// lacking one fails the load naming the stage and the permission, never narrowing the grant.
func TestConfigRefusesPermissionOutsideRoleCeiling(t *testing.T) {
	src := toml(t, t.TempDir())
	_, err := load(t, src)
	check(t, err)
	narrowed := replace(t, src, "[roles.research]\npermission_ceiling = [\"ro\"]", "[roles.research]\npermission_ceiling = [\"rw\"]")
	_, err = load(t, narrowed)
	if err == nil || !strings.Contains(err.Error(), "execute") || !strings.Contains(err.Error(), "ro") {
		t.Fatalf("load with a ceiling lacking ro = %v, want a refusal naming stage execute and ro", err)
	}
}
