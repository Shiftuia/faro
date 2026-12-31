package nodecheck_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/internal/fakebin"
)

const (
	nodeID    = "mini"
	nodeAlias = "mini-lan"
	// imageRef is the check's digest-pinned ref on the host; imageID is that image's ID, which podman save and load
	// keep while the ref does not survive them.
	imageRef = "localhost/faro-toolchain-go@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	imageID  = "3c1f0e9a8d7b6c5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d9c8b7a6f5e4d3c2b1a"
	// nodesEnv is the unit environment's map of node id to ssh alias, one JSON object (ADR 0031: the payload reads
	// no config).
	nodesEnv = "FARO_NODES"
	// hostMarker is what the host workspace's marker.txt holds: the check finds it in its workdir on the node.
	hostMarker = "the host workspace of run 17709\n"
	// sentBytes is what the fake rsync's totals say one push sent.
	sentBytes = 126345678
)

// nodeFixture is one host and one node: R holds the host's paths, R/node the node's (see fakes_test.go), and the
// run directory of one check job placed on the node, as Prepare publishes it.
type nodeFixture struct {
	root     string
	job      contract.Job
	runCount int
}

// newNodeFixture lays out the host (workspace with marker.txt, scratch dir, git read token, module cache, models
// dir) and a node that already holds the read-only sources (token, models) and nothing else: no image, no workspace,
// no cache, no scratch.
func newNodeFixture(t *testing.T) *nodeFixture {
	t.Helper()
	root, err := os.MkdirTemp("", "faro-nc-")
	must(t, err)
	root, err = filepath.EvalSymlinks(root)
	must(t, err)
	t.Cleanup(func() { removeEventually(root) })
	f := &nodeFixture{root: root}
	for _, dir := range []string{"bin", "node-bin", "home", "tmp", "xdg", "host-podman", "node-podman"} {
		must(t, os.MkdirAll(f.path(dir), 0o700))
	}
	self, err := os.Executable()
	must(t, err)
	for dir, roles := range map[string][]string{"bin": {"ssh", "rsync", "host-podman"}, "node-bin": {"node-podman"}} {
		for _, role := range roles {
			name := strings.TrimPrefix(strings.TrimPrefix(role, "host-"), "node-")
			script := "#!/bin/sh\nexport " + fakeRoleEnv + "=" + role + "\nexport " + fakeRootEnv + "=" + shQuote(root) +
				"\nexec " + shQuote(self) + " \"$@\"\n"
			must(t, fakebin.Write(filepath.Join(f.path(dir), name), []byte(script), 0o700))
		}
	}
	put(t, f.path("node-alias"), nodeAlias+"\n")
	put(t, f.path("rsync-sent"), strconv.Itoa(sentBytes)+"\n")
	put(t, f.path("host-podman", "image-ref"), imageRef+"\n")
	put(t, f.path("host-podman", "image-id"), imageID+"\n")
	put(t, f.path("secrets", "git-read.token"), "fixture-read-token\n")
	put(t, f.path("models", "weights.bin"), "weights\n")
	must(t, os.MkdirAll(f.path("cache", "gomod"), 0o700))
	put(t, f.onNode(f.path("secrets", "git-read.token")), "fixture-read-token\n")
	put(t, f.onNode(f.path("models", "weights.bin")), "weights\n")
	must(t, os.MkdirAll(f.onNode(f.path("home")), 0o700))
	f.job = f.checkJob(t, "state")
	return f
}

func (f *nodeFixture) path(elem ...string) string {
	return filepath.Join(append([]string{f.root}, elem...)...)
}

// onNode is where the node holds the host path p: the same absolute path, on the node's own filesystem.
func (f *nodeFixture) onNode(p string) string { return nodeRoot(f.root) + p }

// fromNode is a path or argument the node's podman received, with the node's root taken off again.
func (f *nodeFixture) fromNode(s string) string {
	return strings.ReplaceAll(s, nodeRoot(f.root)+f.root, f.root)
}

// fixtureGit runs git in dir without the owner's configuration or hooks and returns its output.
func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// checkJob is a published check job of runID with its paths under R/<state>, placed on the node: a disk scratch,
// the git read token, a module cache and a models dir as its launch, the thread budget and a GOFLAGS with spaces
// among its variables. Every run is runID, the run the fixture procfs places the payload's lease unit for, so a
// second run of one fixture takes another state dir.
func (f *nodeFixture) checkJob(t *testing.T, state string) contract.Job {
	t.Helper()
	hex := strings.ReplaceAll(runID, "-", "")
	workspace, temp := f.path(state, "workspace", hex), f.path(state, "tmp", hex)
	scratch := filepath.Join(temp, "scratch")
	put(t, filepath.Join(workspace, "marker.txt"), hostMarker)
	put(t, filepath.Join(workspace, "src", "main.go"), "package main\n")
	must(t, os.MkdirAll(scratch, 0o700))
	// The clone the checkout borrows from: on the host alone, whose containers mount its object store.
	clone := f.path(state, "repos", "faro")
	must(t, os.MkdirAll(clone, 0o700))
	fixtureGit(t, clone, "init", "-q", "-b", "main", "--object-format=sha1")
	fixtureGit(t, clone, "commit", "-q", "--allow-empty", "-m", "parent")
	fencing, timeoutS, outputBytes, scratchMiB := contract.Seq(9), 1800, 1<<20, 2048
	base := contract.GitSHA(fixtureGit(t, clone, "rev-parse", "HEAD"))
	placement, toolchain := contract.Key(nodeID), contract.Key("build")
	scratchDir := contract.AbsPath(scratch)
	return contract.Job{
		Schema: "faro.job.v1", StageRunID: runID, TaskID: "01a2724a-b000-7000-8000-000000000001",
		Stage: "check", Kind: contract.StageKindCheck, Attempt: 1, FencingToken: &fencing,
		Paths: contract.JobPaths{RunDir: contract.AbsPath(f.path(state, "runs", hex)),
			Workspace: contract.AbsPath(workspace), TempRoot: contract.AbsPath(f.path(state, "tmp"))},
		Repos: []contract.JobReposElem{{RepoID: "faro", Kind: contract.RepoKindPrimary,
			ClonePath: contract.AbsPath(clone), MainBranch: "main",
			Checkout: &contract.JobReposElemCheckout{Commit: base, FromRun: "01a2724a-b000-7000-8000-000000000002"}}},
		WorkspaceKind: contract.WorkspaceKindRwMain,
		Placement:     &placement,
		Capacity: contract.JobCapacity{Key: "check", CPUTokens: 4, MemMiB: 6144,
			Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512}},
		Timeouts: contract.JobTimeouts{WallS: 3600, StallS: 900, ExitGraceS: 30, StopGraceS: 60, ResumeMinS: 60},
		Spec: contract.JobSpec{Type: contract.JobSpecTypeCheck, Check: &contract.CheckSpec{Image: imageRef,
			Env:      []contract.CheckSpecEnvElem{{Name: "CGO_ENABLED", Value: "0"}},
			TimeoutS: &timeoutS, OutputBytes: &outputBytes}},
		Dev: &contract.DevSpec{Images: contract.DevSpecImages{"build": imageRef}, Protected: []contract.RelPath{},
			ReadOnly: []contract.RelPath{}, CheckArgv: []string{"make", "check"}, Base: &base,
			ScratchMiB: &scratchMiB, Toolchain: &toolchain,
			Harvest: contract.HarvestSpec{MaxChangedFiles: 100, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20,
				MinFreeMiB: 1, Author: contract.GitIdentity{Name: "Faro", Email: "faro@example.invalid"}},
			Launch: &contract.DevLaunch{
				Mounts: []contract.DevLaunchMountsElem{
					{Source: contract.AbsPath(f.path("secrets", "git-read.token")), Target: "/faro/git-read-token", ReadOnly: true},
					{Source: contract.AbsPath(f.path("cache", "gomod")), Target: contract.AbsPath(f.path("cache", "gomod"))},
					{Source: contract.AbsPath(f.path("models")), Target: "/opt/video-models", ReadOnly: true},
				},
				Env: []contract.DevLaunchEnvElem{
					{Name: "GOMAXPROCS", Value: "4"}, {Name: "GOFLAGS", Value: "-trimpath -p=4"},
					{Name: "GOMODCACHE", Value: f.path("cache", "gomod")}, {Name: "ENGINE_MODELS_DIR", Value: "/opt/video-models"},
				},
				ScratchDir: &scratchDir,
			}},
	}
}

// payload is one `faro worker exec` of job, as its unit runs it: the run directory with job.json and lease.json,
// PATH holding the fakes first, and the configured node's alias in the unit environment.
type payload struct {
	runDir string
	cmd    *exec.Cmd
	output *strings.Builder
}

func (f *nodeFixture) start(t *testing.T, job contract.Job) payload {
	t.Helper()
	runDir := string(job.Paths.RunDir)
	must(t, os.MkdirAll(runDir, 0o700))
	raw, err := json.Marshal(job)
	must(t, err)
	if _, err := decode.Decode("faro/job.v1", raw); err != nil {
		t.Fatalf("the fixture job is no valid faro/job.v1: %v", err)
	}
	put(t, filepath.Join(runDir, "job.json"), string(raw))
	lease, err := json.Marshal(map[string]any{"session_id": "01a2724a-b000-7000-8000-0000000000a1",
		"request_id": "01a2724a-b000-7000-8000-0000000000a2", "lease_id": "01a2724a-b000-7000-8000-0000000000a3",
		"seq": 1, "slice": testSlice})
	must(t, err)
	put(t, filepath.Join(runDir, "lease.json"), string(lease))
	nodes, err := json.Marshal(map[string]string{nodeID: nodeAlias})
	must(t, err)
	cmd := exec.CommandContext(livewait.Context(t), faroBinary, "worker", "exec", runDir)
	cmd.Env = []string{"PATH=" + f.path("bin") + ":/usr/bin:/bin", "HOME=" + f.path("home"), "TMPDIR=" + f.path("tmp"),
		"XDG_RUNTIME_DIR=" + f.path("xdg"), "LANG=C", nodesEnv + "=" + string(nodes)}
	output := &strings.Builder{}
	cmd.Stdout, cmd.Stderr = output, output
	must(t, cmd.Start())
	f.runCount++
	return payload{runDir: runDir, cmd: cmd, output: output}
}

// run runs job's payload to its end.
func (f *nodeFixture) run(t *testing.T, job contract.Job) payload {
	t.Helper()
	p := f.start(t, job)
	if err := p.cmd.Wait(); err != nil {
		t.Logf("the payload exited %v:\n%s", err, p.output)
	}
	return p
}

// ended is the run's exit.json.
type ended struct {
	Failure *struct {
		Class contract.FailureClass `json:"class"`
	} `json:"failure"`
	Interrupted bool `json:"interrupted"`
}

func (p payload) exit(t *testing.T) ended {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(p.runDir, "exit.json"))
	if err != nil {
		t.Fatalf("the payload wrote no exit.json (%v); its output:\n%s", err, p.output)
	}
	var e ended
	must(t, json.Unmarshal(raw, &e))
	return e
}

// result is the run's result.json body as a check result; ok is false when the run wrote none.
func (p payload) result(t *testing.T) (contract.CheckResult, bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(p.runDir, "result.json"))
	if os.IsNotExist(err) {
		return contract.CheckResult{}, false
	}
	must(t, err)
	var stored contract.EventPayloadStageRunEndedResult
	must(t, json.Unmarshal(raw, &stored))
	body, err := json.Marshal(stored.Body)
	must(t, err)
	var r contract.CheckResult
	must(t, json.Unmarshal(body, &r))
	return r, true
}

// podmanCalls is every argv side's podman received, the node's with its root taken off its paths.
func (f *nodeFixture) podmanCalls(t *testing.T, side string) [][]string {
	t.Helper()
	calls, err := readLines[[]string](f.path(side+"-podman", "calls.jsonl"))
	must(t, err)
	for _, call := range calls {
		for i := range call {
			call[i] = f.fromNode(call[i])
		}
	}
	return calls
}

// calls is side's podman calls whose verb (after an optional "image"/"container") is verb.
func (f *nodeFixture) calls(t *testing.T, side, verb string) [][]string {
	t.Helper()
	var out [][]string
	for _, call := range f.podmanCalls(t, side) {
		if len(call) == 0 {
			continue
		}
		head := call[0]
		if (head == "image" || head == "container") && len(call) > 1 && call[1] == verb {
			head = verb
		}
		if head == verb {
			out = append(out, call)
		}
	}
	return out
}

// execs is every check exec the node's (or host's) containers received, the node's with its root taken off
// every path, its environment and argv included, as podmanCalls does: the fake ssh moves every fixture path
// onto the node, so a value naming one comes back rewritten.
func (f *nodeFixture) execs(t *testing.T, side string) []execRecord {
	t.Helper()
	recs, err := readLines[execRecord](f.path(side+"-podman", "execs.jsonl"))
	must(t, err)
	for i := range recs {
		recs[i].Workdir = f.fromNode(recs[i].Workdir)
		for j := range recs[i].Env {
			recs[i].Env[j] = f.fromNode(recs[i].Env[j])
		}
		for j := range recs[i].Argv {
			recs[i].Argv[j] = f.fromNode(recs[i].Argv[j])
		}
	}
	return recs
}

// containers is the names of the containers side's podman still holds.
func (f *nodeFixture) containers(t *testing.T, side string) []string {
	t.Helper()
	entries, err := os.ReadDir(f.path(side+"-podman", "containers"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// events is the order of every fake call: "ssh", "rsync", "<side> podman <verb>".
func (f *nodeFixture) events(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(f.path("events"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	return strings.Fields(strings.ReplaceAll(strings.ReplaceAll(string(raw), " ", "_"), "\n", " "))
}

func (f *nodeFixture) rsyncCalls(t *testing.T) [][]string {
	t.Helper()
	calls, err := readLines[[]string](f.path("rsync.jsonl"))
	must(t, err)
	return calls
}

func (f *nodeFixture) sshCalls(t *testing.T) []sshCall {
	t.Helper()
	calls, err := readLines[sshCall](f.path("ssh.jsonl"))
	must(t, err)
	return calls
}

// assertNothingLeftOnNode checks the node holds no container and neither the run's workspace nor its scratch dir.
func (f *nodeFixture) assertNothingLeftOnNode(t *testing.T, job contract.Job) {
	t.Helper()
	if left := f.containers(t, "node"); len(left) != 0 {
		t.Errorf("the node still holds containers %q after the run", left)
	}
	if exists(f.onNode(string(job.Paths.Workspace))) {
		t.Errorf("the node still holds the run's workspace %s after the run", job.Paths.Workspace)
	}
	if scratch := job.Dev.Launch.ScratchDir; scratch != nil && exists(f.onNode(string(*scratch))) {
		t.Errorf("the node still holds the run's scratch dir %s after the run", *scratch)
	}
	if raw, err := os.ReadFile(filepath.Join(string(job.Paths.Workspace), "marker.txt")); err != nil || string(raw) != hostMarker {
		t.Errorf("the host's own workspace lost its marker (%v): the node's cleanup reached the host", err)
	}
}

// set writes a fake's control file under side's podman state.
func (f *nodeFixture) set(t *testing.T, side, name, value string) {
	t.Helper()
	put(t, f.path(side+"-podman", name), value)
}

// flag is the value of the first of names in argv, as "--name value" or "--name=value"; ok false when absent.
func flag(argv []string, name string) (string, bool) {
	for i, a := range argv {
		if a == name && i+1 < len(argv) {
			return argv[i+1], true
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

// flagValues is every value of name in argv, in order.
func flagValues(argv []string, name string) []string {
	var out []string
	for i, a := range argv {
		if a == name && i+1 < len(argv) {
			out = append(out, argv[i+1])
		} else if v, ok := strings.CutPrefix(a, name+"="); ok {
			out = append(out, v)
		}
	}
	return out
}

// containsPair reports name directly followed by value in argv, or name=value.
func containsPair(argv []string, name, value string) bool {
	for i, a := range argv {
		if (a == name && i+1 < len(argv) && argv[i+1] == value) || a == name+"="+value {
			return true
		}
	}
	return false
}

// bytesOf reads a podman size (a count with an optional b, k, m or g unit) as bytes.
func bytesOf(t *testing.T, size string) int64 {
	t.Helper()
	s := strings.ToLower(strings.TrimSuffix(strings.ToLower(size), "b"))
	unit := int64(1)
	switch {
	case strings.HasSuffix(s, "k"):
		unit, s = 1<<10, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		unit, s = 1<<20, strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "g"):
		unit, s = 1<<30, strings.TrimSuffix(s, "g")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("podman size %q is unreadable", size)
	}
	return n * unit
}

func indexOf(events []string, event string) int { return slices.Index(events, event) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path, body string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(body), 0o600))
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

// removeEventually removes root, retrying while an orphaned fake still writes under it.
func removeEventually(root string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for os.RemoveAll(root) != nil && ctx.Err() == nil {
		time.Sleep(50 * time.Millisecond) //nolint:forbidigo // cleanup retries while an orphaned fake still writes
	}
}
