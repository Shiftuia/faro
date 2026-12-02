package main

import (
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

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
			types := []config.WorkType{{Ref: contract.WorkTypeRef{Name: "research"}, Decl: contract.WorkType{
				Stages: []contract.WorkTypeStage{{ID: "deliver", Kind: contract.StageKindDeliver,
					Params: contract.WorkTypeStageParams{DeliverTarget: &tt.target, DeliverRepo: &tt.repo}}},
			}}}
			if err := checkDeliverDeclarations(cfg, types, tt.registry); (err == nil) != tt.admitted {
				t.Fatalf("checkDeliverDeclarations = %v, want admitted %v", err, tt.admitted)
			}
		})
	}
}
