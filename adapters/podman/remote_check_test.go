package podman

import (
	"slices"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func remoteJob(tokens int) contract.Job {
	job := scratchJob()
	job.Capacity = contract.JobCapacity{CPUTokens: tokens, MemMiB: 6144}
	job.Timeouts.WallS = 3600
	return job
}

// A check on another machine keeps its own cgroup, weighs its CPU by tokens without a quota, caps memory with no
// swap and bounds its life by the wall budget, and is created by the image ID it was given.
func TestRemoteCheckCreateHoldsItsOwnCgroupAndLimits(t *testing.T) {
	job := remoteJob(4)
	create := checkCreateArgs("faro-check", job, checkPlan{image: "3c1f", confine: remoteLimits(job)})
	if slices.Contains(create, "--cgroups") || slices.Contains(create, "--cpus") || slices.Contains(create, "--cpu-quota") {
		t.Errorf("create %q sets a cgroup mode or a CPU quota", create)
	}
	for flag, want := range map[string]string{"--cpu-shares": "4096", "--memory": "6144m", "--memory-swap": "6144m", "--timeout": "3600"} {
		if !hasOption(create, flag, want) {
			t.Errorf("create %q lacks %s %s", create, flag, want)
		}
	}
	if create[len(create)-4] != "3c1f" {
		t.Errorf("create %q does not end with the image ID and the idle command", create)
	}
}

func TestRemoteCPUWeightIsProportionalToTokensAndNeverZero(t *testing.T) {
	share := func(tokens int) int {
		limits := remoteLimits(remoteJob(tokens))
		n, err := strconv.Atoi(limits[slices.Index(limits, "--cpu-shares")+1])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if share(6) != 6*share(1) || share(0) != share(1) || share(0) == 0 {
		t.Errorf("shares for 0, 1 and 6 tokens: %d %d %d, want proportional and never zero", share(0), share(1), share(6))
	}
}

func TestOnlyTheTransportsOwnStatusJoinsPodmansLaunchFailures(t *testing.T) {
	local := New(Settings{})
	if !local.launchFailed(125) || !local.launchFailed(127) || local.launchFailed(255) || local.launchFailed(3) {
		t.Error("a local exec's launch failures are 125 to 127 alone")
	}
	remote := New(Settings{Transport: failing{}})
	if !remote.launchFailed(255) || !remote.launchFailed(125) || remote.launchFailed(3) {
		t.Error("a transport's failure status is a launch failure too")
	}
}

type failing struct{ Transport }

func (failing) FailureExit() int { return 255 }
