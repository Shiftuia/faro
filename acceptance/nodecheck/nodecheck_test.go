package nodecheck_test

// Task 17709, AC-1: a check placed on a node runs there in the same container as locally (image by ID, rsynced
// workspace) and leaves no container or workspace behind on success, failure or SIGTERM.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/sshcmd"
)

// The check runs on the node and nowhere else: the node is probed, the image moved by save and load and created by
// its ID, the workspace pushed by rsync -a --delete to its own path, every read-write source made and every
// read-only one found there, the container created with the local isolation flags (cgroups on, CPU by weight,
// memory capped with no swap, the wall budget as its timeout), and the exec's output reaches the host's check.log.
// Afterwards the node holds no container, workspace or scratch, and the host's own workspace is untouched.
func TestANodePlacedCheckRunsInTheLocalContainerOnItsNode(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	job := f.job
	p := f.run(t, job)
	result, ok := p.result(t)
	if !ok {
		t.Fatalf("the run wrote no result; exit.json %+v; output:\n%s", p.exit(t), p.output)
	}
	if result.Status != contract.CheckStatusPassed || result.ExitCode == nil || *result.ExitCode != 0 {
		t.Errorf("result %+v, want passed with exit code 0", result)
	}
	if result.Image != imageRef {
		t.Errorf("result image %q, want the job's digest-pinned ref %q", result.Image, imageRef)
	}
	if !strings.Contains(result.LogTail, "fixture check output") {
		t.Errorf("log tail %q lacks the node exec's output", result.LogTail)
	}
	for _, verb := range []string{"create", "start", "exec"} {
		if calls := f.calls(t, "host", verb); len(calls) != 0 {
			t.Errorf("the host's podman ran %s %q: a node-placed check runs no container on the host", verb, calls)
		}
	}
	creates := f.calls(t, "node", "create")
	if len(creates) != 1 {
		t.Fatalf("the node's podman saw creates %q, want exactly one", creates)
	}
	assertNodeCreate(t, job, creates[0])
	execs := f.execs(t, "node")
	if len(execs) != 1 {
		t.Fatalf("the node's container ran execs %+v, want exactly one", execs)
	}
	assertNodeExec(t, job, execs[0])
	if execs[0].Saw != hostMarker {
		t.Errorf("the check saw marker %q in its workdir on the node, want the host workspace's %q", execs[0].Saw, hostMarker)
	}
	assertRsync(t, f, job)
	assertPushLogged(t, p, sentBytes)
	events := f.events(t)
	info, rsync, create := indexOf(events, "node_podman_info"), indexOf(events, "rsync"), indexOf(events, "node_podman_create")
	if info < 0 || rsync < 0 || create < 0 || info > create || rsync > create || indexOf(events, "node_podman_load") > create {
		t.Errorf("event order %q: want the node probed (podman info), the image loaded and the workspace pushed before its create", events)
	}
	if cache := f.onNode(f.path("cache", "gomod")); !exists(cache) {
		t.Errorf("the read-write cache source %s was not made on the node", cache)
	}
	for _, call := range f.sshCalls(t) {
		if call.Dest != nodeAlias {
			t.Errorf("ssh reached %q, want only the node's alias %q", call.Dest, nodeAlias)
		}
	}
	f.assertNothingLeftOnNode(t, job)
}

// assertNodeCreate checks the node's create is the local check container's: the same isolation flags and entrypoint,
// the workspace and the job's launch mounts and variables exactly, by the image's ID, plus the node's own resource
// flags and nothing that would leave the container without a cgroup or under a CPU quota.
func assertNodeCreate(t *testing.T, job contract.Job, argv []string) {
	t.Helper()
	ws, scratch := string(job.Paths.Workspace), string(*job.Dev.Launch.ScratchDir)
	for _, pair := range [][2]string{
		{"--name", "faro-" + strings.ReplaceAll(runID, "-", "")}, {"--pull", "never"}, {"--runtime", "crun"},
		{"--userns", "keep-id"}, {"--cap-drop", "all"}, {"--security-opt", "no-new-privileges"},
		{"--tmpfs", "/tmp:size=512m,mode=1777"}, {"--entrypoint", "/usr/bin/tini"},
	} {
		if !containsPair(argv, pair[0], pair[1]) {
			t.Errorf("node create %q lacks %s %s", argv, pair[0], pair[1])
		}
	}
	for _, alone := range []string{"--read-only", "--read-only-tmpfs=false"} {
		if !slices.Contains(argv, alone) {
			t.Errorf("node create %q lacks %s", argv, alone)
		}
	}
	if n := len(argv); n < 4 || !slices.Equal(argv[n-3:], []string{"--", "sleep", "infinity"}) ||
		strings.TrimPrefix(argv[n-4], "sha256:") != imageID {
		t.Errorf("node create %q does not end with the image's ID %s and Faro's idle command", argv, imageID)
	}
	if slices.Contains(argv, imageRef) {
		t.Errorf("node create %q names the host's ref, which podman load does not keep", argv)
	}
	wantVolumes := []string{ws + ":" + ws + ":rw", scratch + ":/scratch:rw"}
	for _, m := range job.Dev.Launch.Mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		wantVolumes = append(wantVolumes, string(m.Source)+":"+string(m.Target)+":"+mode)
	}
	if got := flagValues(argv, "--volume"); !slices.Equal(got, wantVolumes) {
		t.Errorf("node create volumes %q, want the local ones %q", got, wantVolumes)
	}
	var wantEnv []string
	for _, e := range job.Dev.Launch.Env {
		wantEnv = append(wantEnv, e.Name+"="+e.Value)
	}
	if got := flagValues(argv, "--env"); !slices.Equal(got, wantEnv) {
		t.Errorf("node create variables %q, want the job's launch %q", got, wantEnv)
	}
	if v, ok := flag(argv, "--cgroups"); ok {
		t.Errorf("node create sets --cgroups %s: a node's check container keeps its own cgroup", v)
	}
	for _, quota := range []string{"--cpus", "--cpu-quota", "--cpu-period"} {
		if _, ok := flag(argv, quota); ok {
			t.Errorf("node create sets %s: CPU is shared by weight, never a quota", quota)
		}
	}
	if shares, ok := flag(argv, "--cpu-shares"); !ok || shares == "" || shares == "0" {
		t.Errorf("node create %q sets no CPU weight (--cpu-shares)", argv)
	}
	memory, okMem := flag(argv, "--memory")
	swap, okSwap := flag(argv, "--memory-swap")
	want := int64(job.Capacity.MemMiB) << 20
	if !okMem || bytesOf(t, memory) != want || !okSwap || bytesOf(t, swap) != want {
		t.Errorf("node create memory %q swap %q, want both the job's %d MiB (a hard ceiling, no swap)", memory, swap, job.Capacity.MemMiB)
	}
	if timeout, ok := flag(argv, "--timeout"); !ok || timeout != strconv.Itoa(job.Timeouts.WallS) {
		t.Errorf("node create --timeout %q, want the job's wall budget %d", timeout, job.Timeouts.WallS)
	}
}

// assertNodeExec checks the exec is the local one: the workspace as workdir, TMPDIR=/scratch then the contract's
// variables, then the argv, each word as the job holds it.
func assertNodeExec(t *testing.T, job contract.Job, rec execRecord) {
	t.Helper()
	if rec.Workdir != string(job.Paths.Workspace) {
		t.Errorf("exec workdir %q, want the workspace %q", rec.Workdir, job.Paths.Workspace)
	}
	want := []string{"TMPDIR=/scratch"}
	for _, e := range job.Spec.Check.Env {
		want = append(want, e.Name+"="+e.Value)
	}
	if !slices.Equal(rec.Env, want) {
		t.Errorf("exec variables %q, want %q", rec.Env, want)
	}
	if !slices.Equal(rec.Argv, job.Dev.CheckArgv) {
		t.Errorf("exec argv %q, want the check argv %q", rec.Argv, job.Dev.CheckArgv)
	}
}

// assertPushLogged checks the payload logged its one workspace push with the run, the node and the bytes rsync says
// it sent, as one plain number.
func assertPushLogged(t *testing.T, p payload, sent int) {
	t.Helper()
	var pushed []string
	for line := range strings.Lines(p.output.String()) {
		if strings.Contains(line, "node_workspace_pushed") {
			pushed = append(pushed, strings.TrimSpace(line))
		}
	}
	if len(pushed) != 1 {
		t.Errorf("the payload logged %d node_workspace_pushed lines, want one; output:\n%s", len(pushed), p.output)
		return
	}
	fields := strings.Fields(pushed[0])
	for _, want := range []string{"stage_run_id=" + runID, "node=" + nodeAlias, "bytes_sent=" + strconv.Itoa(sent)} {
		if !slices.Contains(fields, want) {
			t.Errorf("the push's log line %q lacks %s", pushed[0], want)
		}
	}
}

// assertRsync checks one push of the workspace with -a and --delete to the same path on the node, compressed, with no
// other directory of the node as its basis.
func assertRsync(t *testing.T, f *nodeFixture, job contract.Job) {
	t.Helper()
	calls := f.rsyncCalls(t)
	if len(calls) != 1 {
		t.Fatalf("rsync calls %q, want one push of the workspace", calls)
	}
	flags, positional := parseRsync(calls[0])
	if !flags["a"] && !flags["archive"] || !flags["delete"] {
		t.Errorf("rsync %q, want -a and --delete", calls[0])
	}
	if !flags["z"] && !flags["compress"] {
		t.Errorf("rsync %q does not compress the stream (-z)", calls[0])
	}
	for _, basis := range []string{"link-dest", "copy-dest", "compare-dest"} {
		if flags[basis] {
			t.Errorf("rsync %q uses --%s: a check leaves and needs nothing on the node between runs", calls[0], basis)
		}
	}
	ws := string(job.Paths.Workspace)
	if len(positional) != 2 || filepath.Clean(positional[0]) != ws || filepath.Clean(strings.TrimPrefix(positional[1], nodeAlias+":")) != ws {
		t.Errorf("rsync %q, want %s pushed to %s:%s", calls[0], ws, nodeAlias, ws)
	}
}

// Every word reaches the node's podman as the job holds it, though ssh joins them into one string a shell parses:
// spaces, quotes, $, backquotes, a newline, a glob, a leading dash and an empty value.
func TestAwkwardWordsReachTheNodeIntact(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	job := f.job
	awkward := []contract.CheckSpecEnvElem{
		{Name: "GOFLAGS", Value: "-trimpath -p=4"},
		{Name: "QUOTES", Value: `it's "quoted" and 'single'`},
		{Name: "SHELLY", Value: "$HOME `id` $(touch " + f.path("pwned") + ") ; | & * ~ \\"},
		{Name: "LINES", Value: "first line\nsecond  line\t tab"},
		{Name: "EMPTY", Value: ""},
	}
	job.Spec.Check.Env = awkward
	job.Dev.CheckArgv = []string{"sh", "-c", `printf '%s\n' "$GOFLAGS" && test -n "$HOME"`, "two  spaces", "-dash", "*"}
	job.Dev.Launch.Env = append(job.Dev.Launch.Env, contract.DevLaunchEnvElem{Name: "PRIVATE", Value: "a b\"c'd$e"})
	// A tmpfs scratch: no scratch dir on disk, TMPDIR still /scratch.
	job.Dev.Launch.ScratchDir = nil
	p := f.run(t, job)
	if result, ok := p.result(t); !ok || result.Status != contract.CheckStatusPassed {
		t.Fatalf("result %+v (written %t), want passed; exit.json %+v; output:\n%s", result, ok, p.exit(t), p.output)
	}
	execs := f.execs(t, "node")
	if len(execs) != 1 {
		t.Fatalf("the node's container ran execs %+v, want exactly one", execs)
	}
	assertNodeExec(t, job, execs[0])
	creates := f.calls(t, "node", "create")
	if len(creates) != 1 {
		t.Fatalf("the node's podman saw creates %q, want exactly one", creates)
	}
	if !containsPair(creates[0], "--env", "GOFLAGS=-trimpath -p=4") || !containsPair(creates[0], "--env", "PRIVATE=a b\"c'd$e") {
		t.Errorf("node create %q split or changed a launch variable", creates[0])
	}
	if !containsPair(creates[0], "--tmpfs", "/scratch:size=2048m,mode=1777") {
		t.Errorf("node create %q lacks the scratch tmpfs of the job's scratch_mib", creates[0])
	}
	if exists(f.path("pwned")) || exists(f.onNode(f.path("pwned"))) {
		t.Error("a variable's value ran as a command substitution")
	}
	f.assertNothingLeftOnNode(t, job)
}

// The image moves to the node once: the first run saves it on the host and loads it on the node, a second run
// finds it there by its ID and moves nothing. Both containers are created by that ID, and CPU weight follows each
// run's own cpu tokens in proportion.
func TestTheImageMovesToTheNodeOnceThenIsReused(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	first := f.job
	if result, ok := f.run(t, first).result(t); !ok || result.Status != contract.CheckStatusPassed {
		t.Fatalf("first run result %+v (written %t), want passed", result, ok)
	}
	second := f.checkJob(t, "state-2")
	second.Capacity.CPUTokens = 2
	if result, ok := f.run(t, second).result(t); !ok || result.Status != contract.CheckStatusPassed {
		t.Fatalf("second run result %+v (written %t), want passed", result, ok)
	}
	if saves := f.calls(t, "host", "save"); len(saves) != 1 {
		t.Errorf("the host saved the image %d times %q, want once", len(saves), saves)
	}
	if loads := f.calls(t, "node", "load"); len(loads) != 1 {
		t.Errorf("the node loaded the image %d times %q, want once", len(loads), loads)
	}
	creates := f.calls(t, "node", "create")
	if len(creates) != 2 {
		t.Fatalf("the node's podman saw creates %q, want one per run", creates)
	}
	var shares []int
	for _, argv := range creates {
		if n := len(argv); n < 4 || strings.TrimPrefix(argv[n-4], "sha256:") != imageID {
			t.Errorf("node create %q is not by the image's ID %s", argv, imageID)
		}
		v, _ := flag(argv, "--cpu-shares")
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("node create %q has no positive --cpu-shares", argv)
		}
		shares = append(shares, n)
	}
	if shares[0]*second.Capacity.CPUTokens != shares[1]*first.Capacity.CPUTokens {
		t.Errorf("cpu shares %v for cpu tokens %d and %d, want them in proportion", shares, first.Capacity.CPUTokens, second.Capacity.CPUTokens)
	}
	f.assertNothingLeftOnNode(t, first)
	f.assertNothingLeftOnNode(t, second)
}

// The exit of the node's podman exec, which ssh passes on, maps as locally: 0 and 3 are verdicts, 128+n the signal
// n, 125 a launch failure; ssh's own 255 is a spawn_error, even when it came from the check itself (an accepted
// residual). The node keeps nothing either way.
func TestANodeChecksExitMapsAsLocallyAndLeavesNothing(t *testing.T) {
	t.Parallel()
	killed := "killed"
	for _, tc := range []struct {
		exit     string
		status   contract.CheckStatus
		code     *int64
		signal   *string
		spawnErr bool
	}{
		{exit: "3", status: contract.CheckStatusFailed, code: ptr(int64(3))},
		{exit: "137", status: contract.CheckStatusFailed, signal: &killed},
		{exit: "125", spawnErr: true},
		{exit: "255", spawnErr: true},
	} {
		t.Run("exit-"+tc.exit, func(t *testing.T) {
			t.Parallel()
			f := newNodeFixture(t)
			f.set(t, "node", "check-exit", tc.exit)
			p := f.run(t, f.job)
			result, ok := p.result(t)
			switch {
			case tc.spawnErr:
				if e := p.exit(t); ok || e.Failure == nil || e.Failure.Class != contract.FailureClassSpawnError {
					t.Errorf("exit %s: result written %t, exit.json %+v, want a spawn_error and no verdict", tc.exit, ok, e)
				}
			case !ok:
				t.Errorf("exit %s: no result; exit.json %+v; output:\n%s", tc.exit, p.exit(t), p.output)
			default:
				if result.Status != tc.status || !sameInt(result.ExitCode, tc.code) || !sameString(result.Signal, tc.signal) {
					t.Errorf("exit %s: result status %s exit code %s signal %s, want status %s exit code %s signal %s", tc.exit,
						result.Status, show(result.ExitCode), show(result.Signal), tc.status, show(tc.code), show(tc.signal))
				}
			}
			if len(f.execs(t, "node")) != 1 {
				t.Errorf("exit %s: the node ran execs %+v, want the one check", tc.exit, f.execs(t, "node"))
			}
			f.assertNothingLeftOnNode(t, f.job)
		})
	}
}

// A node ssh cannot reach (every call exit 255) is a spawn_error: no verdict, and no container anywhere.
func TestAnUnreachableNodeIsASpawnError(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	put(t, f.path("node-down"), "")
	p := f.run(t, f.job)
	if _, ok := p.result(t); ok {
		t.Error("an unreachable node produced a check verdict")
	}
	if e := p.exit(t); e.Failure == nil || e.Failure.Class != contract.FailureClassSpawnError {
		t.Errorf("exit.json %+v, want a spawn_error", e)
	}
	if len(f.sshCalls(t)) == 0 {
		t.Error("the payload never tried the node over ssh")
	}
	for _, side := range []string{"host", "node"} {
		if creates := f.calls(t, side, "create"); len(creates) != 0 {
			t.Errorf("the %s's podman created %q for a check whose node is unreachable", side, creates)
		}
	}
}

// A read-only launch source the node lacks (here the models dir) ends the run toolchain_missing before any container,
// and the node keeps nothing of it.
func TestAReadOnlySourceMissingOnTheNodeIsAMissingToolchain(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	must(t, os.RemoveAll(f.onNode(f.path("models"))))
	p := f.run(t, f.job)
	if _, ok := p.result(t); ok {
		t.Error("a node without the models dir produced a check verdict")
	}
	if e := p.exit(t); e.Failure == nil || e.Failure.Class != contract.FailureClassToolchainMissing {
		t.Errorf("exit.json %+v, want toolchain_missing", e)
	}
	if creates := f.calls(t, "node", "create"); len(creates) != 0 {
		t.Errorf("the node created %q though a read-only source is missing there", creates)
	}
	f.assertNothingLeftOnNode(t, f.job)
}

// SIGTERM to the payload while its check runs on the node ends the payload, and the node's container, which a
// dropped ssh session leaves running, is removed over a fresh ssh call, with the workspace and scratch.
func TestASIGTERMedNodeCheckLeavesNothingOnTheNode(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	f.set(t, "node", "check-hang", "")
	p := f.start(t, f.job)
	livewait.Until(t, "the check to run on the node", func() bool { return exists(f.path("node-podman", "exec-entered")) })
	must(t, p.cmd.Process.Signal(syscall.SIGTERM))
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		t.Logf("the payload ended after SIGTERM: %v", err)
	case <-time.After(livewait.Bound(t)):
		_ = p.cmd.Process.Kill()
		t.Logf("the killed payload ended: %v", <-done)
		t.Fatalf("the payload did not end within %s of SIGTERM; output:\n%s", livewait.Bound(t), p.output)
	}
	if _, ok := p.result(t); ok {
		t.Error("a stopped check produced a verdict")
	}
	if e := p.exit(t); !e.Interrupted || e.Failure != nil {
		t.Errorf("exit.json %+v, want an interrupted run with no failure", e)
	}
	f.assertNothingLeftOnNode(t, f.job)
}

// At its start a run on a node sweeps what earlier runs left there: a faro-<32 hex> container and a workspace older
// than the wall budget go; another run's fresh container and workspace, and a container not Faro's, stay.
func TestARunOnANodeSweepsOnlyStaleLeftovers(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	wall := time.Duration(f.job.Timeouts.WallS) * time.Second
	old := time.Now().Add(-2 * wall)
	staleRun, liveRun := "faro-0193a5d000017000800000000000fa23", "faro-0193a5d000017000800000000000fa24"
	for name, created := range map[string]time.Time{staleRun: old, liveRun: time.Now(), "postgres": old} {
		f.set(t, "node", filepath.Join("containers", name), `{"created":`+strconv.FormatInt(created.Unix(), 10)+`,"args":[]}`)
	}
	wsRoot := f.onNode(filepath.Dir(string(f.job.Paths.Workspace)))
	staleWS, liveWS := filepath.Join(wsRoot, "0193a5d000017000800000000000fa23"), filepath.Join(wsRoot, "0193a5d000017000800000000000fa24")
	put(t, filepath.Join(staleWS, "marker.txt"), "stale\n")
	put(t, filepath.Join(liveWS, "marker.txt"), "live\n")
	must(t, os.Chtimes(filepath.Join(staleWS, "marker.txt"), old, old))
	must(t, os.Chtimes(staleWS, old, old))
	if result, ok := f.run(t, f.job).result(t); !ok || result.Status != contract.CheckStatusPassed {
		t.Fatalf("result %+v (written %t), want passed", result, ok)
	}
	left := f.containers(t, "node")
	if slices.Contains(left, staleRun) {
		t.Errorf("the stale run container %s is still on the node", staleRun)
	}
	if !slices.Contains(left, liveRun) || !slices.Contains(left, "postgres") {
		t.Errorf("the node holds %q, want the live run's container and the foreign one kept", left)
	}
	if exists(staleWS) {
		t.Errorf("the stale workspace %s is still on the node", staleWS)
	}
	if !exists(liveWS) {
		t.Errorf("the live run's workspace %s was removed", liveWS)
	}
}

// A check placed on the host still runs in the host's own container, by its ref and under the lease's cgroup, with
// no ssh or rsync, though nodes are configured.
func TestACheckPlacedOnTheHostStaysOnTheHost(t *testing.T) {
	t.Parallel()
	f := newNodeFixture(t)
	job := f.job
	host := contract.Key("host")
	job.Placement, job.Capacity.Host = &host, nil
	p := f.run(t, job)
	if result, ok := p.result(t); !ok || result.Status != contract.CheckStatusPassed {
		t.Fatalf("result %+v (written %t), want passed; exit.json %+v; output:\n%s", result, ok, p.exit(t), p.output)
	}
	if calls := f.sshCalls(t); len(calls) != 0 {
		t.Errorf("a host-placed check called ssh %+v", calls)
	}
	if calls := f.rsyncCalls(t); len(calls) != 0 {
		t.Errorf("a host-placed check called rsync %q", calls)
	}
	creates := f.calls(t, "host", "create")
	if len(creates) != 1 || !slices.Contains(creates[0], imageRef) || !containsPair(creates[0], "--cgroups", "disabled") {
		t.Errorf("host creates %q, want one by the ref inside the lease's cgroup (--cgroups disabled)", creates)
	}
	if left := f.containers(t, "host"); len(left) != 0 {
		t.Errorf("the host still holds containers %q", left)
	}
}

func ptr[T any](v T) *T { return &v }

// show is *v as text, or null.
func show[T any](v *T) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(*v)
}

func sameInt(got *contract.Int64, want *int64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return int64(*got) == *want
}

func sameString(got, want *string) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return *got == *want
}

// A node has no clone. Even an output reachable only via Faro's private
// refs must travel with the workspace, along with its history.
func TestNodePushCarriesBorrowedHistoryWithoutTheHostClone(t *testing.T) {
	f := newNodeFixture(t)
	t.Setenv("PATH", f.path("bin")+":"+os.Getenv("PATH"))
	job := f.job
	clone, ws := string(job.Repos[0].ClonePath), string(job.Paths.Workspace)
	git := func(dir string, args ...string) string { t.Helper(); return fixtureGit(t, dir, args...) }
	git(clone, "switch", "--detach")
	put(t, filepath.Join(clone, "marker.txt"), hostMarker)
	git(clone, "add", "marker.txt")
	git(clone, "commit", "-qm", "output")
	pin := git(clone, "rev-parse", "HEAD")
	git(clone, "update-ref", "refs/faro/out/fixture", pin)
	git(clone, "switch", "main")
	job.Repos[0].Checkout.Commit = contract.GitSHA(pin)
	must(t, os.RemoveAll(ws))
	git(f.root, "clone", "--shared", "--no-checkout", clone, ws)
	git(ws, "checkout", "--detach", pin)
	put(t, filepath.Join(ws, ".faro-owner"), runID)
	transfer := podman.WorkspaceTransfer{Node: sshcmd.New(nodeAlias)}
	must(t, transfer.Push(t.Context(), job))
	must(t, os.Rename(clone, clone+"-parked"))
	node := f.onNode(ws)
	if exists(filepath.Join(node, ".git", "objects", "info", "alternates")) {
		t.Error("the pushed checkout still points at the host's object store")
	}
	if got := git(node, "log", "--format=%s"); got != "output\nparent" {
		t.Errorf("pushed history %q, want the output and its parent", got)
	}
	if got := git(node, "show", "HEAD:marker.txt"); got != strings.TrimSpace(hostMarker) {
		t.Errorf("pushed pin contains %q", got)
	}
}
