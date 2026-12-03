package main

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

// stageNeeds is a research-shaped declaration: an agent stage with the given result schema and workspace params,
// then a deliver stage to target, leasing the configured repo, with the given params and the agent stage as input.
type stageNeeds struct {
	target, repo, agentRepo contract.Key
	schema                  contract.OutputContract
	deliverParams           contract.StageDeliverParams
	agentParams             contract.StageAgentParams
}

func (n stageNeeds) types() []config.WorkType {
	dir := contract.WorkspaceKindDir
	schema := n.schema
	if schema == "" {
		schema = "faro/result.research.v2"
	}
	execute := contract.WorkTypeStage{ID: "execute", Kind: contract.StageKindExecute, Capacity: "agent",
		InputFrom: []contract.Key{}, Agent: &contract.StageAgent{
			Role: "research", Permissions: []contract.Permission{contract.PermissionRo},
			Workspace: contract.StageAgentWorkspace{Zero: &dir}, Image: "agent", ResultSchema: schema,
			Guidance: "Investigate offline.", Params: n.agentParams,
		}}
	if n.agentRepo != "" {
		repo := n.agentRepo
		execute.RepoLease = &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &repo}
	}
	repo := n.repo
	deliver := contract.WorkTypeStage{ID: "deliver", Kind: contract.StageKindDeliver, Capacity: "light",
		RepoLease: &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &repo},
		InputFrom: []contract.Key{"execute"},
		Deliver:   &contract.StageDeliver{Target: n.target, Params: n.deliverParams},
	}
	return []config.WorkType{{Ref: contract.WorkTypeRef{Name: "research"}, Decl: contract.WorkType{
		Stages: []contract.WorkTypeStage{execute, deliver},
	}}}
}

// Serve admits a deliver stage exactly when the registry the payload builds
// holds its target and the config holds its repo: one registry, so an adapter
// added to the payload is admitted at startup, and one serve admits is never
// missing when the deliver run starts (ADR 0030).
func TestServeAdmitsExactlyTheRegistrysDeliverTargets(t *testing.T) {
	built, err := buildDeliverers()
	if err != nil {
		t.Fatal(err)
	}
	memory := map[contract.Key]worker.Deliverer{"memory": delivertest.NewMemory()}
	cfg := contract.Config{Repos: []contract.ConfigReposElem{{ID: "notes"}}}
	for _, tt := range []struct {
		name         string
		target, repo contract.Key
		registry     map[contract.Key]worker.Deliverer
		admitted     bool
	}{
		{"payload registry, vault", "vault", "notes", built, true},
		{"payload registry, unbuilt target", "memory", "notes", built, false},
		{"other registry, its target", "memory", "notes", memory, true},
		{"other registry, vault", "vault", "notes", memory, false},
		{"unconfigured repo", "vault", "elsewhere", built, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			types := stageNeeds{target: tt.target, repo: tt.repo}.types()
			if err := checkStageNeeds(cfg, types, tt.registry); (err == nil) != tt.admitted {
				t.Fatalf("checkStageNeeds = %v, want admitted %v", err, tt.admitted)
			}
		})
	}
}

// Serve refuses, before it opens its database, a stage whose needs an adapter rejects: a Deliverer refusing the
// stage's params or the schemas of its input stages, a workspace kind refusing params it does not take, and a lease
// on any stage kind naming a repo config lacks. The refusal names the work type and the stage. INV-3
func TestServeRefusesStageNeedsItsAdaptersReject(t *testing.T) {
	built, err := buildDeliverers()
	if err != nil {
		t.Fatal(err)
	}
	cfg := contract.Config{Repos: []contract.ConfigReposElem{{ID: "notes"}}}
	for _, tt := range []struct {
		name, stage string
		needs       stageNeeds
	}{
		{"vault params", "deliver", stageNeeds{deliverParams: contract.StageDeliverParams{"notes_dir": "elsewhere"}}},
		{"source vault cannot render", "deliver", stageNeeds{schema: "faro/result.triage.v1"}},
		{"workspace params", "execute", stageNeeds{agentParams: contract.StageAgentParams{"depth": 2}}},
		{"agent stage leasing an unconfigured repo", "execute", stageNeeds{agentRepo: "elsewhere"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			needs := tt.needs
			needs.target, needs.repo = "vault", "notes"
			err := checkStageNeeds(cfg, needs.types(), built)
			if err == nil || !strings.Contains(err.Error(), "research") || !strings.Contains(err.Error(), tt.stage) {
				t.Fatalf("checkStageNeeds = %v, want a refusal naming research and stage %s", err, tt.stage)
			}
		})
	}
	if err := checkStageNeeds(cfg, stageNeeds{target: "vault", repo: "notes"}.types(), built); err != nil {
		t.Fatalf("checkStageNeeds refused research's own needs: %v", err)
	}
}

// The startup check asks whichever Deliverer the stage names, not the vault's rules: a branch-shaped Deliverer that
// takes only a check verdict refuses a deliver stage fed by research and admits one fed by a check.
func TestServeRefusesADeliverStageWhoseInputItsDelivererCannotTake(t *testing.T) {
	registry := map[contract.Key]worker.Deliverer{"branch": delivertest.NewBranch()}
	cfg := contract.Config{Repos: []contract.ConfigReposElem{{ID: "notes"}}}
	err := checkStageNeeds(cfg, stageNeeds{target: "branch", repo: "notes"}.types(), registry)
	if err == nil || !strings.Contains(err.Error(), "research") || !strings.Contains(err.Error(), "deliver") {
		t.Fatalf("checkStageNeeds = %v, want a refusal naming research and stage deliver", err)
	}
	fed := stageNeeds{target: "branch", repo: "notes", schema: delivertest.BranchSource}
	if err := checkStageNeeds(cfg, fed.types(), registry); err != nil {
		t.Fatalf("checkStageNeeds refused a check verdict the Deliverer takes: %v", err)
	}
}
