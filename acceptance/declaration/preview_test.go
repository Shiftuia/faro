package declaration_test

// Preview work types: a declaration may name the capabilities it still lacks and load as a preview, which intake
// refuses; an active declaration may name no gap and need nothing Faro has not built.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

const devSchemaFile = "schemas/result.dev.v1.json"

var devGaps = []contract.Key{"rw-workspace", "harvest", "check-stage", "local-branch-delivery"}

// devRepoLite is the shipped dev.repo-lite declaration as a generic JSON document, a fresh copy on every call.
func devRepoLite(t testing.TB) map[string]any {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &d))
	return d
}

// loadDev runs the work-type loader over d with the result schema it names.
func loadDev(t testing.TB, d map[string]any) ([]worktype.Declaration, error) {
	t.Helper()
	return worktype.Load(map[string][]byte{
		"dev.repo-lite.json": encode(t, d),
		devSchemaFile:        shipped.AllSchemas(t)[devSchemaFile],
	})
}

// preview turns d into a preview naming one gap.
func preview(d map[string]any) {
	d["status"] = "preview"
	d["gaps"] = []any{"later"}
}

// withCheckStage puts a check stage between research's execute and deliver stages: execute's done enters it,
// passed enters deliver and failed opens a failure gate.
func withCheckStage(t testing.TB, d map[string]any) {
	t.Helper()
	d["stages"] = append(d["stages"].([]any), map[string]any{
		"id": "check", "kind": "check", "capacity": "check", "repo_lease": nil, "input_from": []any{"execute"},
		"agent": nil, "deliver": nil, "check": map[string]any{"image": "agent", "params": map[string]any{}},
	})
	to := func(stage, gate any) map[string]any { return map[string]any{"stage": stage, "gate": gate, "end": nil} }
	edges := d["edges"].([]any)
	for _, e := range edges {
		if m := e.(map[string]any); m["from"] == "execute" && m["on"] == "done" {
			m["to"] = to("check", nil)
		}
	}
	d["edges"] = append(edges,
		map[string]any{"from": "check", "on": "passed", "to": to("deliver", nil)},
		map[string]any{"from": "check", "on": "failed", "to": to(nil, "failure")})
}

// previewWithCheck is research as a preview with a check stage.
func previewWithCheck(t testing.TB, d map[string]any) {
	t.Helper()
	withCheckStage(t, d)
	preview(d)
}

func named(t testing.TB, decls []worktype.Declaration, name contract.Key) worktype.Declaration {
	t.Helper()
	for _, d := range decls {
		if d.Ref.Name == name {
			return d
		}
	}
	t.Fatalf("no declaration %s among %d", name, len(decls))
	return worktype.Declaration{}
}

func wantEdge(t testing.TB, d worktype.Declaration, from contract.Key, on contract.StageOutcome, want string) {
	t.Helper()
	to, ok := d.Graph.Next(from, on)
	got := "none"
	switch {
	case !ok:
	case to.Stage != nil:
		got = "stage " + string(*to.Stage)
	case to.Gate != nil:
		got = "gate " + string(*to.Gate)
	case to.End != nil:
		got = "end " + string(*to.End)
	}
	if got != want {
		t.Errorf("%s.%s goes to %s, want %s", from, on, got, want)
	}
}

// The shipped dev.repo-lite loads beside research as a preview naming its four gaps, with item 6's graph: an
// agent writing a fresh checkout of the task's one repo, a check of its output, and a local branch for the human
// merge, all on the repo's toolchain image. Research stays active with no gap.
func TestDevRepoLiteShipsAsPreview(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	research := named(t, decls, "research")
	equal(t, "research status", research.Decl.Status, contract.WorkTypeStatusActive)
	equal(t, "research gaps", len(research.Decl.Gaps), 0)

	dev := named(t, decls, "dev.repo-lite")
	equal(t, "version", dev.Ref.Version, 1)
	equal(t, "status", dev.Decl.Status, contract.WorkTypeStatusPreview)
	if !slices.Equal(dev.Decl.Gaps, devGaps) {
		t.Fatalf("gaps %v, want %v", dev.Decl.Gaps, devGaps)
	}
	if !slices.Equal(dev.Decl.Intake.Repos, []contract.RepoCount{contract.RepoCountOne}) {
		t.Fatalf("intake repos %v, want one", dev.Decl.Intake.Repos)
	}
	equal(t, "entry", dev.Graph.Entry(), contract.Key("implement"))

	implement, _ := dev.Graph.Stage("implement")
	equal(t, "implement kind", implement.Kind, contract.StageKindExecute)
	equal(t, "implement capacity", implement.Capacity, contract.Key("agent-build"))
	equal(t, "implement lease", implement.RepoLease, (*contract.StageRepoLease)(nil))
	if !slices.Equal(implement.InputFrom, []contract.Key{"implement"}) || implement.Agent == nil {
		t.Fatalf("implement %+v, want an agent stage taking its own output", implement)
	}
	a := implement.Agent
	equal(t, "role", a.Role, contract.Key("dev"))
	equal(t, "role override", a.RoleOverride, false)
	if !slices.Equal(a.Permissions, []contract.Permission{contract.PermissionRw}) {
		t.Fatalf("permissions %v, want rw", a.Permissions)
	}
	if a.Workspace.Zero != nil || a.Workspace.Many != nil || a.Workspace.One == nil || *a.Workspace.One != contract.WorkspaceKindRwMain {
		t.Fatalf("workspace %+v, want rw-main for one repo alone", a.Workspace)
	}
	equal(t, "implement image", a.Image, contract.Key("repo-toolchain"))
	equal(t, "result schema", a.ResultSchema, contract.OutputContract("faro/result.dev.v1"))

	check, _ := dev.Graph.Stage("check")
	equal(t, "check kind", check.Kind, contract.StageKindCheck)
	equal(t, "check capacity", check.Capacity, contract.Key("check"))
	equal(t, "check lease", check.RepoLease, (*contract.StageRepoLease)(nil))
	if !slices.Equal(check.InputFrom, []contract.Key{"implement"}) || check.Check == nil || check.Agent != nil || check.Deliver != nil {
		t.Fatalf("check %+v, want a check sub-object alone taking implement's output", check)
	}
	equal(t, "check image", check.Check.Image, contract.Key("repo-toolchain"))

	deliver, _ := dev.Graph.Stage("deliver")
	equal(t, "deliver capacity", deliver.Capacity, contract.Key("light"))
	if deliver.Deliver == nil || deliver.Deliver.Target != "local-branch" || !slices.Equal(deliver.InputFrom, []contract.Key{"check"}) {
		t.Fatalf("deliver %+v, want target local-branch taking the check's output", deliver)
	}
	if deliver.RepoLease == nil || deliver.RepoLease.From != contract.StageRepoLeaseFromTaskPrimary {
		t.Fatalf("deliver lease %+v, want the task's primary repo", deliver.RepoLease)
	}

	wantEdge(t, dev, "implement", contract.StageOutcomeDone, "stage check")
	wantEdge(t, dev, "implement", contract.StageOutcomeBlocked, "gate decision")
	wantEdge(t, dev, "check", contract.StageOutcomePassed, "stage deliver")
	wantEdge(t, dev, "check", contract.StageOutcomeFailed, "gate failure")
	wantEdge(t, dev, "deliver", contract.StageOutcomeDelivered, "end checked")
	wantEdge(t, dev, "deliver", contract.StageOutcomeRejected, "gate failure")
}

// Status and gaps agree: an active declaration names no gap and needs nothing unbuilt, a preview names at least
// one gap. A built type may still ship as a preview. INV-3
func TestDeclarationStatusRules(t *testing.T) {
	for _, tc := range []struct {
		name     string
		base     func(testing.TB) map[string]any
		edit     func(d map[string]any)
		mentions []string
	}{
		{name: "preview turned active with its gaps", base: devRepoLite, mentions: []string{"dev.repo-lite", "rw-workspace"},
			edit: func(d map[string]any) { d["status"] = "active" }},
		{name: "preview turned active without its gaps", base: devRepoLite, mentions: []string{"implement", "not yet"},
			edit: func(d map[string]any) { d["status"] = "active"; delete(d, "gaps") }},
		{name: "preview naming no gap", base: devRepoLite, mentions: []string{"dev.repo-lite", "gap"},
			edit: func(d map[string]any) { d["gaps"] = []any{} }},
		{name: "gap named twice", base: devRepoLite, mentions: []string{"gaps"},
			edit: func(d map[string]any) { d["gaps"] = []any{"harvest", "harvest"} }},
		{name: "active declaration naming a gap", base: research, mentions: []string{"research", "later"},
			edit: func(d map[string]any) { d["status"] = "active"; d["gaps"] = []any{"later"} }},
		{name: "built type as a preview", base: research, edit: preview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.base(t)
			tc.edit(d)
			loader := load
			if d["name"] == "dev.repo-lite" {
				loader = loadDev
			}
			decls, err := loader(t, d)
			if tc.mentions == nil {
				must(t, err)
				equal(t, "status", decls[0].Decl.Status, contract.WorkTypeStatusPreview)
				if !slices.Equal(decls[0].Decl.Gaps, []contract.Key{"later"}) {
					t.Fatalf("gaps %v, want [later]", decls[0].Decl.Gaps)
				}
				return
			}
			for _, m := range tc.mentions {
				if err == nil || !strings.Contains(err.Error(), m) {
					t.Fatalf("load = %v, want a refusal naming %q", err, tc.mentions)
				}
			}
		})
	}
}

// Each capability item 6 builds is part of the format already: an active stage needing one fails the load naming
// the stage and saying it is not built yet; the same declaration as a preview loads, so it can ship before the
// code that runs it.
func TestUnbuiltCapabilitiesLoadOnlyAsPreview(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		edit        func(t testing.TB, d map[string]any)
	}{
		{"permission rw", "execute", func(t testing.TB, d map[string]any) { agent(t, d)["permissions"] = []any{"rw"} }},
		{"workspace rw-main", "execute", func(t testing.TB, d map[string]any) { workspace(t, d)["one"] = "rw-main" }},
		{"image repo-toolchain", "execute", func(t testing.TB, d map[string]any) { agent(t, d)["image"] = "repo-toolchain" }},
		{"stage kind check", "check", withCheckStage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := research(t)
			tc.edit(t, d)
			_, err := load(t, d)
			if err == nil || !strings.Contains(err.Error(), tc.stage) || !strings.Contains(err.Error(), "not yet") {
				t.Fatalf("active load = %v, want a refusal naming stage %s as not yet built", err, tc.stage)
			}
			preview(d)
			decls, err := load(t, d)
			must(t, err)
			equal(t, "status", decls[0].Decl.Status, contract.WorkTypeStatusPreview)
		})
	}
}
