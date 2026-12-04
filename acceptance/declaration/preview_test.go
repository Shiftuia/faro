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

var devGaps = []contract.Key{"local-branch-delivery"}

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

// withCheckStage makes research's execute stage writable and puts a check stage between it and deliver: execute's
// done enters it, passed enters deliver and failed opens a failure gate.
func withCheckStage(t testing.TB, d map[string]any) {
	t.Helper()
	writable(t, d)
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

// The shipped dev.repo-lite loads beside research as a preview naming its one gap, with item 6's graph: an
// agent writing a fresh checkout of the task's one repo, a check of its output, and a local branch for the human
// merge, all on the repo's toolchain image, the agent and the check on the open network. Research stays active with
// no gap.
func TestDevRepoLiteShipsAsPreview(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	research := named(t, decls, "research")
	equal(t, "research status", research.Decl.Status, contract.WorkTypeStatusActive)
	equal(t, "research gaps", len(research.Decl.Gaps), 0)

	dev := named(t, decls, "dev.repo-lite")
	equal(t, "version", dev.Ref.Version, 4)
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
	for _, s := range []contract.Key{"implement", "check"} {
		if got := networkOf(t, dev, s); got != contract.StageNetworkOpen {
			t.Errorf("%s network %s, want open", s, got)
		}
	}
	equal(t, "deliver network", networkOf(t, dev, "deliver"), contract.StageNetworkNone)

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
		// active is a declaration the loader takes as active: all it still lacks is its Deliverer, which serve's
		// startup check refuses.
		active bool
	}{
		{name: "preview turned active with its gaps", base: devRepoLite, mentions: []string{"dev.repo-lite", "local-branch-delivery"},
			edit: func(d map[string]any) { d["status"] = "active" }},
		{name: "preview turned active without its gaps", base: devRepoLite, active: true,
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
			if tc.active {
				must(t, err)
				equal(t, "status", decls[0].Decl.Status, contract.WorkTypeStatusActive)
				return
			}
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

// The check kind is built: an active declaration whose check stage takes an rw-main stage's output loads, while a
// check of a read-only stage, which records no commit, fails the load naming the check stage. INV-3
func TestCheckStageLoadsActiveOnAWritableInput(t *testing.T) {
	d := research(t)
	withCheckStage(t, d)
	decls, err := load(t, d)
	must(t, err)
	equal(t, "status", decls[0].Decl.Status, contract.WorkTypeStatusActive)
	if check, ok := decls[0].Graph.Stage("check"); !ok || check.Kind != contract.StageKindCheck {
		t.Fatalf("check stage %+v, want kind check", check)
	}

	d = research(t)
	withCheckStage(t, d)
	a := agent(t, d)
	a["permissions"], a["image"] = []any{"ro"}, "agent"
	a["workspace"] = map[string]any{"zero": nil, "one": "ro-main", "many": nil}
	if _, err := load(t, d); err == nil || !strings.Contains(err.Error(), "check") {
		t.Fatalf("load = %v, want a refusal naming the check stage of a read-only input", err)
	}
}

// networkOf is stage id's declared network, none when the declaration omits it.
func networkOf(t testing.TB, d worktype.Declaration, id contract.Key) contract.StageNetwork {
	t.Helper()
	s, ok := d.Graph.Stage(id)
	if !ok {
		t.Fatalf("no stage %s", id)
	}
	if s.Network == nil {
		return contract.StageNetworkNone
	}
	return *s.Network
}

// A stage declares the network its container gets, none when it says nothing: research, which predates the key,
// keeps its released digest (TestShippedDeclarationsKeepTheirReleasedDigests) and stays off the network. Only a
// stage that runs a container may ask for the open network. INV-3
func TestStageNetworkIsDeclaredAndDefaultsToNone(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	r := named(t, decls, "research")
	for _, id := range []contract.Key{"execute", "deliver"} {
		equal(t, string(id)+" network", networkOf(t, r, id), contract.StageNetworkNone)
	}

	for _, tc := range []struct {
		name, mention string
		edit          func(d map[string]any)
	}{
		{"deliver on the open network", "deliver", func(d map[string]any) { stage(t, d, "deliver")["network"] = "open" }},
		{"a network value the schema lacks", "network", func(d map[string]any) { stage(t, d, "execute")["network"] = "web" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := research(t)
			tc.edit(d)
			if _, err := load(t, d); err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
	d := research(t)
	stage(t, d, "execute")["network"] = "open"
	decls, err = load(t, d)
	must(t, err)
	equal(t, "execute network", networkOf(t, decls[0], "execute"), contract.StageNetworkOpen)
}
