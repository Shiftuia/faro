package declaration_test

// Design before tests (task 17744): the shipped dev.repo v13 enters an M or L task at a read-only design stage whose
// note every later agent stage reads, while an S task enters at write_tests as before. Both are data: entry_by_tier
// routes a tier to its entry and context_from carries a stage's newest result into another stage's jobs, each
// validated by the loader.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// designSchema is the architect's result schema.
const designSchema = contract.OutputContract("faro/result.design.v1")

// shippedDevRepo is the loaded shipped dev.repo.
func shippedDevRepo(t *testing.T) worktype.Declaration {
	t.Helper()
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	return named(t, decls, "dev.repo")
}

// AC-2: the tier routing is the declaration's rule: S (unlisted) enters at entry, write_tests, as v11 did; M and L
// enter at design.
func TestDevRepoV13EntersMAndLTasksAtDesignAndSTasksAtWriteTests(t *testing.T) {
	dev := shippedDevRepo(t)
	equal(t, "version", dev.Ref.Version, 13)
	equal(t, "entry", dev.Decl.Entry, contract.Key("write_tests"))
	if got := dev.Decl.EntryByTier; len(got) != 2 || got["M"] != "design" || got["L"] != "design" {
		t.Fatalf("entry_by_tier %v, want M and L at design and S unlisted", got)
	}
	for tier, want := range map[contract.Tier]contract.Key{contract.TierS: "write_tests", contract.TierM: "design",
		contract.TierL: "design"} {
		equal(t, "entry of tier "+string(tier), dev.Graph.EntryFor(tier), want)
	}
}

// AC-1: design is a read-only architect run on the main branch, writing faro/result.design.v1 (done or blocked, the
// envelope question on blocked, the note required on done); its note reaches write_tests, implement and review through
// context_from, and a redesign rereads its own earlier note the same way. Its done goes straight on to write_tests:
// the owner approves no design. A blocked design opens a decision gate, and review's redesign returns to it once,
// then opens a failure gate.
func TestDevRepoV13DesignsFirstAndHandsItsNoteOn(t *testing.T) {
	dev := shippedDevRepo(t)
	s, ok := dev.Graph.Stage("design")
	if !ok || s.Kind != contract.StageKindExecute || s.Agent == nil || s.RepoLease != nil || s.Capacity != "agent" {
		t.Fatalf("design %+v, want an agent stage on capacity agent without a lease", s)
	}
	a := s.Agent
	if a.Role != "architect" || a.RoleOverride || !slices.Equal(a.Permissions, []contract.Permission{contract.PermissionRo}) ||
		a.Workspace.One == nil || *a.Workspace.One != contract.WorkspaceKindRoMain || a.Workspace.Zero != nil ||
		a.Workspace.Many != nil || a.Image != "agent" || a.ResultSchema != designSchema || len(a.ProtectOutputsOf) != 0 ||
		a.WritesProtectedPaths {
		t.Fatalf("design agent %+v, want a read-only architect on ro-main writing %s", *a, designSchema)
	}
	if !slices.Equal(s.InputFrom, []contract.Key{"review"}) || !slices.Equal(s.ContextFrom, []contract.Key{"design"}) {
		t.Fatalf("design input_from %v context_from %v, want the review's findings as input and its own earlier note "+
			"as context", s.InputFrom, s.ContextFrom)
	}
	result, ok := dev.Graph.Result("design")
	keys := slices.Clone(result.RoutingKeys)
	slices.Sort(keys)
	if !ok || !slices.Equal(keys, []contract.StageOutcome{"blocked", "done"}) || !result.Question {
		t.Fatalf("design result %+v, want statuses done and blocked with the envelope question", result)
	}
	if rule := a.Outcomes["done"]; !slices.Equal(rule.RequiredMembers, []contract.ResultMember{"design_md"}) {
		t.Fatalf("design done rule %+v, want design_md required", rule)
	}

	for _, id := range []contract.Key{"write_tests", "implement", "review"} {
		st, _ := dev.Graph.Stage(id)
		if !slices.Equal(st.ContextFrom, []contract.Key{"design"}) {
			t.Errorf("%s context_from %v, want [design]: the note is an input of every later agent stage", id, st.ContextFrom)
		}
		if slices.Contains(st.InputFrom, "design") {
			t.Errorf("%s input_from %v lists design: the note is context, never the one result the stage answers",
				id, st.InputFrom)
		}
	}
	for _, id := range []contract.Key{"check", "deliver", "integrate"} {
		if st, _ := dev.Graph.Stage(id); len(st.ContextFrom) != 0 {
			t.Errorf("%s context_from %v, want none on a stage that is not an agent's", id, st.ContextFrom)
		}
	}

	wantEdge(t, dev, "design", contract.StageOutcomeDone, "stage write_tests")
	wantEdge(t, dev, "design", contract.StageOutcomeBlocked, "gate decision")
	wantEdge(t, dev, "review", "redesign", "stage design")
	wantBound(t, dev, "review", "redesign", 1, "gate failure")
	// A review's changes go on to implement, never back to design.
	wantEdge(t, dev, "review", "changes", "stage implement")
}

// devRepoDoc is the shipped dev.repo as a generic JSON document.
func devRepoDoc(t *testing.T) map[string]any {
	t.Helper()
	return shippedDoc(t, "dev.repo")
}

// withoutRedesign drops review's redesign from d: review on faro/result.review.v2 without its edge or rule, so design
// is reachable only through entry_by_tier.
func withoutRedesign(t *testing.T, d map[string]any) {
	t.Helper()
	a := agentOf(t, d, "review")
	a["result_schema"] = "faro/result.review.v2"
	delete(a["outcomes"].(map[string]any), "redesign")
	var edges []any
	for _, e := range d["edges"].([]any) {
		if m := e.(map[string]any); m["from"] != "review" || m["on"] != "redesign" {
			edges = append(edges, e)
		}
	}
	d["edges"] = edges
}

// entry_by_tier names stages of the declaration; a stage reachable only from a tier's entry loads, one reachable from
// no entry is refused naming it, and a tier outside S, M and L is refused. AC-2
func TestEntryByTierIsAValidatedDeclarationRule(t *testing.T) {
	t.Run("a stage reached only from a tier's entry loads", func(t *testing.T) {
		d := devRepoDoc(t)
		withoutRedesign(t, d)
		decls, err := loadNamed(t, d)
		must(t, err)
		equal(t, "entry of M", decls[0].Graph.EntryFor(contract.TierM), contract.Key("design"))
		equal(t, "entry of S", decls[0].Graph.EntryFor(contract.TierS), contract.Key("write_tests"))
	})
	for _, tc := range []struct {
		name  string
		edit  func(t *testing.T, d map[string]any)
		words []string
	}{
		{"a tier entering at a stage the declaration lacks", func(t *testing.T, d map[string]any) {
			d["entry_by_tier"] = map[string]any{"M": "architecture", "L": "design"}
		}, []string{"entry_by_tier", "architecture"}},
		{"a stage no entry reaches", func(t *testing.T, d map[string]any) {
			withoutRedesign(t, d)
			delete(d, "entry_by_tier")
		}, []string{"design"}},
		{"a tier the task spec has no value for", func(t *testing.T, d map[string]any) {
			d["entry_by_tier"] = map[string]any{"XL": "design"}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := devRepoDoc(t)
			tc.edit(t, d)
			_, err := loadNamed(t, d)
			if err == nil {
				t.Fatal("load succeeded, want a refusal")
			}
			for _, w := range tc.words {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal %q does not name %q", err, w)
				}
			}
		})
	}
}

// context_from sits only on an execute stage and lists execute stages of the declaration, each once (the stage itself
// included, as design does); a refusal names the declaring stage and context_from. AC-1
func TestContextFromIsAValidatedDeclarationRule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(t *testing.T, d map[string]any)
		words []string
	}{
		{"a stage the declaration lacks", func(t *testing.T, d map[string]any) {
			stage(t, d, "implement")["context_from"] = []any{"architecture"}
		}, []string{"context_from", "implement", "architecture"}},
		{"a check stage listed", func(t *testing.T, d map[string]any) {
			stage(t, d, "review")["context_from"] = []any{"design", "check"}
		}, []string{"context_from", "review"}},
		{"a deliver stage listed", func(t *testing.T, d map[string]any) {
			stage(t, d, "write_tests")["context_from"] = []any{"deliver"}
		}, []string{"context_from", "write_tests"}},
		{"on a check stage", func(t *testing.T, d map[string]any) {
			stage(t, d, "check")["context_from"] = []any{"design"}
		}, []string{"context_from", "check"}},
		{"a stage listed twice", func(t *testing.T, d map[string]any) {
			stage(t, d, "implement")["context_from"] = []any{"design", "design"}
		}, []string{"context_from"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := devRepoDoc(t)
			tc.edit(t, d)
			_, err := loadNamed(t, d)
			if err == nil {
				t.Fatal("load succeeded, want a refusal")
			}
			for _, w := range tc.words {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal %q does not name %q", err, w)
				}
			}
		})
	}
	t.Run("another execute stage and the stage itself load", func(t *testing.T) {
		d := devRepoDoc(t)
		stage(t, d, "implement")["context_from"] = []any{"design", "write_tests", "implement"}
		decls, err := loadNamed(t, d)
		must(t, err)
		if s, _ := decls[0].Graph.Stage("implement"); !slices.Equal(s.ContextFrom, []contract.Key{"design", "write_tests", "implement"}) {
			t.Fatalf("implement context_from %v, want the declared order kept", s.ContextFrom)
		}
	})
}
