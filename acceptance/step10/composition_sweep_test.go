package step10_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
)

const foreignDeployment contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000042"

// Step 10b AC-3. A subsequent daemon instance keeps the deployment's scope.
// The inspection can overturn a seemingly local candidate from the listing.
func TestContainerSweepUsesDeploymentLabel(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		job := f.job
		turnRuntime := containerRuntime(f)
		var finished bool
		t.Cleanup(func() {
			if !finished {
				ctx, cancel := livewait.Detached(t)
				defer cancel()
				must(t, turnRuntime.Close(ctx, job))
			}
		})
		out, err := turnRuntime.Run(withTimeout(t), invocationFor(job))
		must(t, err)
		if out.Result == nil {
			t.Fatalf("fixture turn did not produce a result: %+v", out.Failure)
		}
		var launched []containerInspection
		must(t, readInspection(f.fake.root, &launched))
		if len(launched) != 1 {
			t.Fatal("fixture launched no container")
		}
		if got := launched[0].Config.Labels["faro.deployment"]; got != string(deploymentID) {
			t.Errorf("created container deployment label = %q, want %q", got, deploymentID)
		}
		must(t, turnRuntime.Close(withTimeout(t), job))
		finished = true
		verifyDeploymentSweep(t, f)
	})
}

func verifyDeploymentSweep(t *testing.T, f runFixture) {
	t.Helper()
	local := containerListing(runID, instanceID)
	foreign := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000044", instanceID)
	unscoped := containerListing("0193a1b2-c3d4-7e5f-8a9b-000000000045", instanceID)
	delete(unscoped.Labels, "faro.deployment")
	fakeInventory(t, f.fake, []listing{local, foreign, unscoped})
	foreign.Labels["faro.deployment"] = string(foreignDeployment)
	writeJSON(t, filepath.Join(f.fake.root, "inspect-inventory"), []listing{local, foreign, unscoped})
	f.fake.put(t, "calls", "")
	f.settings.instanceID = "0193a1b2-c3d4-7e5f-8a9b-000000000043"
	var lookedUp []contract.UUID
	must(t, containerRuntime(f).Sweep(withTimeout(t), func(_ context.Context, run contract.UUID) (bool, error) {
		lookedUp = append(lookedUp, run)
		return false, nil
	}))
	if len(lookedUp) != 1 || lookedUp[0] != runID {
		t.Errorf("sweep queried ownership for %v, want only the deployment's prior run", lookedUp)
	}
	requireInspectedRemoval(t, f.fake.calls(t), local)
}

func readInspection(root string, out *[]containerInspection) error {
	body, err := os.ReadFile(filepath.Join(root, "created-inspection"))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}
