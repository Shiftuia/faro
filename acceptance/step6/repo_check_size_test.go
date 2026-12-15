package step6_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worktype"
)

// Task 50935 (AC-1, AC-2, AC-3): per-repo check_cpu_tokens and check_mem_mib drive check placement,
// the broker request of host checks and integrate runs, and reload cleanly for the next admission
// while a running check keeps the need it was admitted with.

func optInt(v int) *int { return &v }

func newSizedRig(t *testing.T, repoSizes map[contract.Key][2]*int, nodes ...contract.NodeRow) *hostRig {
	t.Helper()
	cfg := foundConfig(t)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 6, MemMiB: 7168}
	cfg.Nodes = nodes
	cfg.Repos = slices.Clone(cfg.Repos)
	for i := range cfg.Repos {
		if pair, ok := repoSizes[cfg.Repos[i].ID]; ok {
			cfg.Repos[i].CheckCPUTokens = pair[0]
			cfg.Repos[i].CheckMemMiB = pair[1]
		}
	}
	second := cfg.Routing.Accounts[0]
	second.ID, second.TokenFile = "second-account", second.TokenFile+".second"
	cfg.Routing.Accounts = append(slices.Clone(cfg.Routing.Accounts), second)
	if len(nodes) > 0 {
		cfg.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
		cfg.Limits.NodeMinFreeDiskMiB = 20480
	}
	files := shipped.AllWorkTypes(t)
	f := setupWithDeclarations(t, cfg, files)
	shipped.SeedAllResultSchemas(t, f.db)
	seedFrozenSchemas(t, f, files)
	for _, code := range []string{"checked", "landed", "failed", "review_exhausted", "check_exhausted",
		"test_return_exhausted", "conflict_exhausted", "integrate_failed"} {
		write(t, f.db, `INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES (?, 'declaration', 1)
			ON CONFLICT DO NOTHING`, code)
	}
	r := &hostRig{t: t, f: f, now: instant(epoch), b: &fifoHost{Fake: brokertest.NewFake("held")}}
	r.e = f.brokerEngine(func() time.Time { return r.now }, r.b)
	if len(nodes) > 0 {
		r.e.SetNodeProber(okProber{})
		must(t, r.e.ProbeNodes(t.Context()))
	}
	return r
}

func (r *hostRig) jobCapacity(run contract.UUID) contract.JobCapacity {
	r.t.Helper()
	raw := scalar[string](r.t, r.f.peer, `SELECT json_extract(payload_json,'$.job.capacity')
		FROM outbox WHERE stage_run_id=? AND kind='start_job'`, run)
	var cap contract.JobCapacity
	must(r.t, json.Unmarshal([]byte(raw), &cap))
	return cap
}

func (r *hostRig) nodeStatus(id contract.Key) contract.NodeStatus {
	r.t.Helper()
	res, err := engine.Nodes(r.t.Context(), r.f.peer, r.e.Config(), r.e.NodeBook(), r.now)
	must(r.t, err)
	for _, n := range res.Nodes {
		if n.ID == id {
			return n
		}
	}
	r.t.Fatalf("node %q not in engine.Nodes: %+v", id, res.Nodes)
	return contract.NodeStatus{}
}

func reloadWorkTypeBodies(t *testing.T) []engine.WorkTypeBody {
	t.Helper()
	files := shipped.WithSchemas(t, shipped.AllWorkTypes(t))
	decls, err := worktype.Load(files)
	must(t, err)
	bodies := make([]engine.WorkTypeBody, 0, len(decls))
	for _, d := range decls {
		bodies = append(bodies, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	return bodies
}

func (r *hostRig) reloadRepoSize(repo contract.Key, cpu, mem *int) {
	r.t.Helper()
	next := r.e.Config()
	next.Repos = slices.Clone(next.Repos)
	for i := range next.Repos {
		if next.Repos[i].ID == repo {
			next.Repos[i].CheckCPUTokens = cpu
			next.Repos[i].CheckMemMiB = mem
		}
	}
	_, err := r.e.Reload(r.t.Context(), next, contract.GitSHA(strings.Repeat("a", 40)), reloadWorkTypeBodies(r.t))
	must(r.t, err)
}

func wantCap(t *testing.T, label string, got, expected contract.JobCapacity) {
	t.Helper()
	if encoded(t, got) != encoded(t, expected) {
		t.Fatalf("%s: got %s, want %s", label, encoded(t, got), encoded(t, expected))
	}
}

// AC-1, AC-3: two 4-token checks fit an 8-token node together; a third overflows to the host
// requesting the repo's 4-token need (not the 6-token check ceiling).
func TestTwoFourTokenRepoChecksFitOneEightTokenNodeTogether(t *testing.T) {
	r := newSizedRig(t,
		map[contract.Key][2]*int{"hostres": {optInt(4), optInt(4096)}},
		contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432},
	)
	nodeWant := contract.JobCapacity{Key: "check", CPUTokens: 4, MemMiB: 4096,
		Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512}}

	t1 := r.submitOn("sized-1", "hostres")
	c1 := r.toCheck(t1, commitOf("sized-1"))
	want(t, r.placement(c1.run), "mini")
	wantCap(t, "first check job", r.jobCapacity(c1.run), nodeWant)
	wantCap(t, "first check broker", r.b.Requests[c1.run].Capacity, nodeWant)

	t2 := r.submitOn("sized-2", "hostres")
	c2 := r.toCheck(t2, commitOf("sized-2"))
	want(t, r.placement(c2.run), "mini")
	wantCap(t, "second check job", r.jobCapacity(c2.run), nodeWant)
	wantCap(t, "second check broker", r.b.Requests[c2.run].Capacity, nodeWant)

	mini := r.nodeStatus("mini")
	want(t, mini.CPUTokensUsed, 8)
	want(t, mini.MemMiBUsed, 8192)
	want(t, len(mini.Checks), 2)

	// A third 4-token check does not fit mini (8/8 used) and queues on the host with the repo's 4-token need.
	t3 := r.submitOn("sized-3", "hostres")
	c3 := r.toCheck(t3, commitOf("sized-3"))
	want(t, r.placement(c3.run), "")
	hostWant := contract.JobCapacity{Key: "check", CPUTokens: 4, MemMiB: 4096}
	wantCap(t, "overflow check job", r.jobCapacity(c3.run), hostWant)
	wantCap(t, "overflow check broker", r.b.Requests[c3.run].Capacity, hostWant)
}

// AC-1, AC-3: a repo without check_cpu_tokens/check_mem_mib falls back to [capacity.check] (6, 7168);
// a second unsized check overflows an 8-token node to the host with (6, 7168), while a 2-token repo
// check still fits the remaining 2 tokens on the node.
func TestAbsentRepoCheckSizeFallsBackToCheckRowInPlacementAndBroker(t *testing.T) {
	r := newSizedRig(t,
		map[contract.Key][2]*int{"hostres": {optInt(2), optInt(2048)}},
		contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432},
	)
	t1 := r.submitOn("default-1", "second-brain")
	c1 := r.toCheck(t1, commitOf("default-1"))
	want(t, r.placement(c1.run), "mini")
	wantCap(t, "unsized node check", r.jobCapacity(c1.run), contract.JobCapacity{
		Key: "check", CPUTokens: 6, MemMiB: 7168, Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512},
	})

	t2 := r.submitOn("default-2", "second-brain")
	c2 := r.toCheck(t2, commitOf("default-2"))
	want(t, r.placement(c2.run), "")
	wantCap(t, "unsized host check broker", r.b.Requests[c2.run].Capacity, contract.JobCapacity{
		Key: "check", CPUTokens: 6, MemMiB: 7168,
	})

	// A 2-token repo check fits the 2 tokens left on mini beside the 6-token unsized check.
	t3 := r.submitOn("small-fit", "hostres")
	c3 := r.toCheck(t3, commitOf("small-fit"))
	want(t, r.placement(c3.run), "mini")
	wantCap(t, "small repo check alongside unsized", r.jobCapacity(c3.run), contract.JobCapacity{
		Key: "check", CPUTokens: 2, MemMiB: 2048, Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512},
	})
	mini := r.nodeStatus("mini")
	want(t, mini.CPUTokensUsed, 8)
	want(t, mini.MemMiBUsed, 9216)
}

// AC-1: integrate's merged check also takes its need from the repo row when set, else from [capacity.check].
func TestIntegrateMergedCheckUsesRepoCheckSizeOrFallsBack(t *testing.T) {
	r := newSizedRig(t, map[contract.Key][2]*int{"hostres": {optInt(3), optInt(3072)}})

	toIntegrate := func(key, repo string) (checkRun, integRun pendingRun) {
		t.Helper()
		task := r.submitOn(key, repo)
		commit := commitOf(key)
		checkRun = r.toCheck(task, commit)
		r.end(task, checkRun, checkDone(t, "passed", commit)(checkRun.run))
		rev := r.start(task, "review")
		r.end(task, rev, reviewDoneAs("faro/result.review.v3", "approve", nil)(rev.run))
		deliv := r.start(task, "deliver")
		r.end(task, deliv, delivered(commit)(deliv.run))
		integRun = r.start(task, "integrate")
		return checkRun, integRun
	}

	sizedCheck, sizedInteg := toIntegrate("integ-sized", "hostres")
	wantSized := contract.JobCapacity{Key: "check", CPUTokens: 3, MemMiB: 3072}
	wantCap(t, "sized check broker", r.b.Requests[sizedCheck.run].Capacity, wantSized)
	wantCap(t, "sized integrate job", r.jobCapacity(sizedInteg.run), wantSized)
	wantCap(t, "sized integrate broker", r.b.Requests[sizedInteg.run].Capacity, wantSized)

	defCheck, defInteg := toIntegrate("integ-default", "second-brain")
	wantDef := contract.JobCapacity{Key: "check", CPUTokens: 6, MemMiB: 7168}
	wantCap(t, "default check broker", r.b.Requests[defCheck.run].Capacity, wantDef)
	wantCap(t, "default integrate job", r.jobCapacity(defInteg.run), wantDef)
	wantCap(t, "default integrate broker", r.b.Requests[defInteg.run].Capacity, wantDef)
}

// AC-2, AC-3: reloading a repo's check size changes the next admission (both placement and broker request)
// while a check already running keeps the need it was admitted with.
func TestReloadChangesNextCheckAdmissionWhileRunningCheckKeepsItsNeed(t *testing.T) {
	r := newSizedRig(t, nil, contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432})

	t1 := r.submitOn("before-reload", "hostres")
	c1 := r.toCheck(t1, commitOf("before-reload"))
	want(t, r.placement(c1.run), "mini")
	wantBefore := contract.JobCapacity{Key: "check", CPUTokens: 6, MemMiB: 7168,
		Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512}}
	wantCap(t, "check admitted before reload", r.jobCapacity(c1.run), wantBefore)

	// Reload hostres down to 2 tokens, 2048 MiB.
	r.reloadRepoSize("hostres", optInt(2), optInt(2048))

	// The check admitted before reload still holds its 6-token need on mini.
	wantCap(t, "running check kept its need", r.jobCapacity(c1.run), wantBefore)
	mini := r.nodeStatus("mini")
	want(t, mini.CPUTokensUsed, 6)
	want(t, mini.MemMiBUsed, 7168)

	// The next check admitted after reload uses the reloaded 2-token need and fits mini beside c1.
	t2 := r.submitOn("after-reload", "hostres")
	c2 := r.toCheck(t2, commitOf("after-reload"))
	want(t, r.placement(c2.run), "mini")
	wantAfter := contract.JobCapacity{Key: "check", CPUTokens: 2, MemMiB: 2048,
		Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512}}
	wantCap(t, "check admitted after reload", r.jobCapacity(c2.run), wantAfter)
	mini = r.nodeStatus("mini")
	want(t, mini.CPUTokensUsed, 8)
	want(t, mini.MemMiBUsed, 9216)

	// Reloading back to absent restores the [capacity.check] fallback for the next admission.
	r.reloadRepoSize("hostres", nil, nil)
	t3 := r.submitOn("after-clear", "hostres")
	c3 := r.toCheck(t3, commitOf("after-clear"))
	want(t, r.placement(c3.run), "")
	wantCap(t, "check after clearing repo size", r.b.Requests[c3.run].Capacity, contract.JobCapacity{
		Key: "check", CPUTokens: 6, MemMiB: 7168,
	})
	wantCap(t, "c1 still kept its admitted need", r.jobCapacity(c1.run), wantBefore)
	wantCap(t, "c2 still kept its admitted need", r.jobCapacity(c2.run), wantAfter)
}
