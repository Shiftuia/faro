package step3_test

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 50935 (AC-1, AC-3): core takes a check run's need and an integrate run's merged-check need
// from the task's primary [[repos]] row when check_cpu_tokens / check_mem_mib are set, else from
// the stage's `check` capacity row. Node placement still pairs it with capacity.host (`remote-check`),
// and non-check stages keep their own capacity rows.

func sizedDevWorld(t *testing.T, repoCPU, repoMem *int) *devWorld {
	t.Helper()
	d := placedDevWorld(t)
	d.env.Config.Repos = slices.Clone(d.env.Config.Repos)
	for i := range d.env.Config.Repos {
		if d.env.Config.Repos[i].ID == "hostres" {
			d.env.Config.Repos[i].CheckCPUTokens = repoCPU
			d.env.Config.Repos[i].CheckMemMiB = repoMem
		}
	}
	return d
}

func TestCheckJobCapacityUsesRepoCheckSizeOrFallsBackToCheckRow(t *testing.T) {
	for _, tc := range []struct {
		name             string
		repoCPU, repoMem *int
		placement        contract.Key
		wantCPU, wantMem int
		wantHost         *contract.JobCapacityHost
	}{
		{
			name: "both set on node", repoCPU: ptr(4), repoMem: ptr(4096), placement: "mini",
			wantCPU: 4, wantMem: 4096, wantHost: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512},
		},
		{
			name: "both set on host", repoCPU: ptr(4), repoMem: ptr(4096), placement: "host",
			wantCPU: 4, wantMem: 4096,
		},
		{
			name: "cpu only falls back to check mem", repoCPU: ptr(2), placement: "mini",
			wantCPU: 2, wantMem: 7168, wantHost: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512},
		},
		{
			name: "mem only falls back to check cpu", repoMem: ptr(4096), placement: "host",
			wantCPU: 6, wantMem: 4096,
		},
		{
			name: "absent falls back to check row", placement: "mini",
			wantCPU: 6, wantMem: 7168, wantHost: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sizedDevWorld(t, tc.repoCPU, tc.repoMem)
			// Verify execute stage keeps its own capacity row, unaffected by repo check sizing.
			tests := d.submit()
			testsJob := d.admit(tests)
			sameJSON(t, "write_tests capacity", testsJob.Capacity, contract.JobCapacity{
				Key: "agent-build", CPUTokens: 1, MemMiB: 4096,
			})
			d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
			impl := d.next(tests, "implement")
			check := v9Implement(t, d, impl, sha("1"), sha("2"))
			job := admitPlaced(t, d, check, tc.placement)
			equal(t, "kind", job.Kind, contract.StageKindCheck)
			sameJSON(t, "check capacity", job.Capacity, contract.JobCapacity{
				Key: "check", CPUTokens: tc.wantCPU, MemMiB: tc.wantMem, Host: tc.wantHost,
			})
		})
	}
}

// The integrate run holds only the light share whatever the repo's check size; the merged check it asks for when main
// moved is a check stage and takes the repo's size, else the check row.
func TestMergedCheckCapacityUsesRepoCheckSizeOrFallsBackToCheckRow(t *testing.T) {
	for _, tc := range []struct {
		name             string
		repoCPU, repoMem *int
		wantCPU, wantMem int
	}{
		{name: "both set", repoCPU: ptr(3), repoMem: ptr(3072), wantCPU: 3, wantMem: 3072},
		{name: "cpu only", repoCPU: ptr(2), wantCPU: 2, wantMem: 7168},
		{name: "mem only", repoMem: ptr(4096), wantCPU: 6, wantMem: 4096},
		{name: "absent falls back to check row", wantCPU: 6, wantMem: 7168},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sizedDevWorld(t, tc.repoCPU, tc.repoMem)
			_, integ := v9ToIntegrate(t, d)
			job := d.admit(integ)
			equal(t, "kind", job.Kind, contract.StageKindIntegrate)
			equal(t, "integrate capacity key", job.Capacity.Key, contract.Key("light"))
			d.finish(integ, integrateSchema, "unchecked", integrateBody("unchecked", sha("9"), sha("8")), output(integ, sha("9"), sha("8")))
			merged := d.next(integ, "merged_check")
			job = d.admit(merged)
			equal(t, "kind", job.Kind, contract.StageKindCheck)
			sameJSON(t, "merged check capacity", job.Capacity, contract.JobCapacity{
				Key: "check", CPUTokens: tc.wantCPU, MemMiB: tc.wantMem,
			})
		})
	}
}
