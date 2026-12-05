// Package declaration_test pins the work-type declaration format faro.work-type.v2: every stage declares what it
// needs (capacity, an optional repo lease, its input stages and the one sub-object its kind owns), and the loader
// refuses a declaration whose needs disagree with each other or name what Faro has not built.
package declaration_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worktype"
)

// The shipped research declaration states each stage's needs as data: the agent stage its capacity, role, read-only
// workspaces by repo count, image key, result schema and guidance; the deliver stage its capacity, the configured
// vault repo it leases, its input stage and its target. A second load pins the same bundle.
func TestResearchDeclaresItsStageNeeds(t *testing.T) {
	decls, err := worktype.Load(shipped.WorkTypes(t))
	must(t, err)
	var decl worktype.Declaration
	for _, d := range decls {
		if d.Ref.Name == "research" {
			decl = d
		}
	}
	equal(t, "research version", decl.Ref.Version, 6)
	if !slices.Equal(decl.Decl.Intake.Repos, []contract.RepoCount{contract.RepoCountZero, contract.RepoCountOne, contract.RepoCountMany}) {
		t.Fatalf("intake repos %v, want zero, one, many", decl.Decl.Intake.Repos)
	}

	execute, ok := decl.Graph.Stage("execute")
	if !ok || execute.Agent == nil || execute.Deliver != nil {
		t.Fatalf("execute stage %+v, want an agent sub-object alone", execute)
	}
	equal(t, "execute capacity", execute.Capacity, contract.Key("agent"))
	equal(t, "execute lease", execute.RepoLease, (*contract.StageRepoLease)(nil))
	equal(t, "execute inputs", len(execute.InputFrom), 0)
	a := execute.Agent
	equal(t, "role", a.Role, contract.Key("research"))
	equal(t, "role override", a.RoleOverride, true)
	if !slices.Equal(a.Permissions, []contract.Permission{contract.PermissionRo}) {
		t.Fatalf("permissions %v, want ro", a.Permissions)
	}
	for count, want := range map[string]*contract.WorkspaceKind{
		"zero": a.Workspace.Zero, "one": a.Workspace.One, "many": a.Workspace.Many,
	} {
		if want == nil {
			t.Fatalf("workspace slot %s is null", count)
		}
	}
	equal(t, "zero repos", *a.Workspace.Zero, contract.WorkspaceKindDir)
	equal(t, "one repo", *a.Workspace.One, contract.WorkspaceKindRoMain)
	equal(t, "many repos", *a.Workspace.Many, contract.WorkspaceKindRoMainSet)
	equal(t, "image key", a.Image, contract.Key("agent"))
	equal(t, "result schema", a.ResultSchema, shipped.ResearchSchema)
	if !strings.Contains(a.Guidance, "offline") {
		t.Fatalf("guidance %q, want the research stage text", a.Guidance)
	}
	equal(t, "agent params", len(a.Params), 0)

	deliver, ok := decl.Graph.Stage("deliver")
	if !ok || deliver.Deliver == nil || deliver.Agent != nil {
		t.Fatalf("deliver stage %+v, want a deliver sub-object alone", deliver)
	}
	equal(t, "deliver capacity", deliver.Capacity, contract.Key("light"))
	if deliver.RepoLease == nil || deliver.RepoLease.From != contract.StageRepoLeaseFromConfig ||
		deliver.RepoLease.RepoID == nil || *deliver.RepoLease.RepoID != "second-brain" {
		t.Fatalf("deliver lease %+v, want the configured repo second-brain", deliver.RepoLease)
	}
	if !slices.Equal(deliver.InputFrom, []contract.Key{"execute"}) {
		t.Fatalf("deliver inputs %v, want execute", deliver.InputFrom)
	}
	equal(t, "deliver target", deliver.Deliver.Target, contract.Key("vault"))
	equal(t, "deliver params", len(deliver.Deliver.Params), 0)

	again, err := worktype.Load(shipped.WorkTypes(t))
	must(t, err)
	equal(t, "reloaded pin", again[0].Ref, decls[0].Ref)
}

// Each loader rule on stage needs refuses its breaker, naming the stage (or alias) at fault; one valid edit, a lease
// of the task's primary repo on the agent stage of a one-repo type, loads, so a lease is a need of any kind. INV-3
func TestLoaderRefusesEachStageNeedRule(t *testing.T) {
	type doc = map[string]any
	oneRepoOnly := func(d doc) {
		intake(d)["repos"] = []any{"one"}
		intake(d)["aliases"] = []any{doc{"name": "research.repo", "repos": "one"}}
		workspace(t, d)["zero"], workspace(t, d)["many"] = nil, nil
	}
	for _, tc := range []struct {
		name, mention string
		edit          func(d doc)
		loads         bool
	}{
		{name: "execute also sets deliver", mention: "execute", edit: func(d doc) {
			stage(t, d, "execute")["deliver"] = doc{"target": "vault", "params": doc{}}
		}},
		{name: "execute without agent", mention: "execute", edit: func(d doc) { stage(t, d, "execute")["agent"] = nil }},
		{name: "deliver also sets agent", mention: "deliver", edit: func(d doc) {
			stage(t, d, "deliver")["agent"] = copyJSON(t, agent(t, d))
		}},
		{name: "deliver without deliver", mention: "deliver", edit: func(d doc) { stage(t, d, "deliver")["deliver"] = nil }},
		{name: "input from a missing stage", mention: "deliver", edit: func(d doc) {
			stage(t, d, "deliver")["input_from"] = []any{"execute", "nowhere"}
		}},
		{name: "input from a deliver stage", mention: "execute", edit: func(d doc) {
			stage(t, d, "execute")["input_from"] = []any{"deliver"}
		}},
		{name: "input listed twice", mention: "input_from", edit: func(d doc) {
			stage(t, d, "deliver")["input_from"] = []any{"execute", "execute"}
		}},
		{name: "deliver without input", mention: "deliver", edit: func(d doc) { stage(t, d, "deliver")["input_from"] = []any{} }},
		{name: "task_primary lease naming a repo", mention: "deliver", edit: func(d doc) {
			stage(t, d, "deliver")["repo_lease"] = doc{"from": "task_primary", "repo_id": "second-brain"}
		}},
		{name: "task_primary lease while intake takes zero repos", mention: "deliver", edit: func(d doc) {
			stage(t, d, "deliver")["repo_lease"] = doc{"from": "task_primary", "repo_id": nil}
		}},
		{name: "config lease without a repo", mention: "deliver", edit: func(d doc) {
			stage(t, d, "deliver")["repo_lease"] = doc{"from": "config", "repo_id": nil}
		}},
		{name: "deliver without a lease", mention: "deliver", edit: func(d doc) { stage(t, d, "deliver")["repo_lease"] = nil }},
		{name: "null slot for a taken count", mention: "execute", edit: func(d doc) { workspace(t, d)["zero"] = nil }},
		{name: "slot for a count intake refuses", mention: "execute", edit: func(d doc) {
			intake(d)["repos"] = []any{"one", "many"}
		}},
		{name: "alias for a count intake refuses", mention: "research.multi", edit: func(d doc) {
			intake(d)["repos"] = []any{"zero", "one"}
			workspace(t, d)["many"] = nil
		}},
		// A check stage's structure holds for a preview too, so these edits make research one first.
		{name: "check without input", mention: "check", edit: func(d doc) {
			previewWithCheck(t, d)
			stage(t, d, "check")["input_from"] = []any{}
		}},
		{name: "check also sets agent", mention: "check", edit: func(d doc) {
			previewWithCheck(t, d)
			stage(t, d, "check")["agent"] = copyJSON(t, agent(t, d))
		}},
		{name: "check without check", mention: "check", edit: func(d doc) {
			previewWithCheck(t, d)
			stage(t, d, "check")["check"] = nil
		}},
		{name: "execute also sets check", mention: "execute", edit: func(d doc) {
			previewWithCheck(t, d)
			stage(t, d, "execute")["check"] = doc{"image": "agent", "params": doc{}}
		}},
		{name: "deliver input from a check stage", loads: true, edit: func(d doc) {
			previewWithCheck(t, d)
			stage(t, d, "deliver")["input_from"] = []any{"check"}
		}},
		{name: "agent stage leasing the task's primary repo", loads: true, edit: func(d doc) {
			oneRepoOnly(d)
			stage(t, d, "execute")["repo_lease"] = doc{"from": "task_primary", "repo_id": nil}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := research(t)
			tc.edit(d)
			_, err := load(t, d)
			if tc.loads {
				must(t, err)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
}

// writable makes research's execute stage an rw stage on rw-main for one repo, on the repo's toolchain image.
func writable(t testing.TB, d map[string]any) {
	t.Helper()
	intake(d)["repos"], intake(d)["aliases"] = []any{"one"}, []any{}
	a := agent(t, d)
	a["permissions"], a["image"] = []any{"rw"}, "repo-toolchain"
	a["workspace"] = map[string]any{"zero": nil, "one": "rw-main", "many": nil}
}

// The writable workspace is built: an active rw stage on rw-main for one repo, on the reserved toolchain image, loads.
// rw, rw-main and the toolchain image come only together and only for one repo, so no stage writes a checkout
// read-only runs share, and every writable job carries the dev block its Prepare needs.
func TestLoaderPairsRwWithTheRwMainWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(t testing.TB, d map[string]any)
	}{
		{"rw on ro-main", func(t testing.TB, d map[string]any) { workspace(t, d)["one"] = "ro-main" }},
		{"rw-main with ro alone", func(t testing.TB, d map[string]any) { agent(t, d)["permissions"] = []any{"ro"} }},
		{"rw-main in the zero slot", func(t testing.TB, d map[string]any) {
			intake(d)["repos"] = []any{"zero", "one"}
			workspace(t, d)["zero"] = "rw-main"
		}},
		{"rw-main in the many slot", func(t testing.TB, d map[string]any) {
			intake(d)["repos"] = []any{"one", "many"}
			workspace(t, d)["many"] = "rw-main"
		}},
		{"rw-main beside a read-only many slot", func(t testing.TB, d map[string]any) {
			intake(d)["repos"] = []any{"one", "many"}
			workspace(t, d)["many"] = "ro-main-set"
		}},
		{"rw-main beside a dir zero slot", func(t testing.TB, d map[string]any) {
			intake(d)["repos"] = []any{"zero", "one"}
			workspace(t, d)["zero"] = "dir"
		}},
		{"rw-main on a config image", func(t testing.TB, d map[string]any) { agent(t, d)["image"] = "agent" }},
		{"toolchain image on ro-main", func(t testing.TB, d map[string]any) {
			agent(t, d)["permissions"] = []any{"ro"}
			workspace(t, d)["one"] = "ro-main"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := research(t)
			writable(t, d)
			tc.edit(t, d)
			if _, err := decode.Decode("faro/work-type.v2", encode(t, d)); err != nil {
				t.Fatalf("the format refuses %s: %v", tc.name, err)
			}
			if _, err := load(t, d); err == nil || !strings.Contains(err.Error(), "execute") {
				t.Fatalf("load = %v, want a refusal naming stage execute", err)
			}
		})
	}
	d := research(t)
	writable(t, d)
	decls, err := load(t, d)
	must(t, err)
	equal(t, "status", decls[0].Decl.Status, contract.WorkTypeStatusActive)
}
