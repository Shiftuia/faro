package step10_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

type runFixture struct {
	fake     fakePodman
	job      contract.Job
	settings containerSettings
}

func preparedRun(t *testing.T) runFixture {
	t.Helper()
	return preparedRunFor(t, runID, 1)
}

func preparedRunFor(t *testing.T, id contract.UUID, attempt int) runFixture {
	t.Helper()
	root := shortDir(t)
	job := exampleJob(t)
	job.StageRunID, job.Attempt = id, attempt
	job.Paths = contract.JobPaths{
		RunDir:    contract.AbsPath(filepath.Join(root, "runs", strings.ReplaceAll(string(id), "-", ""))),
		Workspace: contract.AbsPath(filepath.Join(root, "work")),
		TempRoot:  contract.AbsPath(filepath.Join(root, "temp")),
	}
	job.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(root, "account.token"))
	job.Spec.Agent.Image = image
	job.Repos[0].ClonePath = contract.AbsPath(filepath.Join(root, "clone"))
	live := contract.AbsPath(filepath.Join(root, "live"))
	job.Repos[0].LivePath = &live
	job.Timeouts = contract.JobTimeouts{WallS: 30, StallS: 10, ExitGraceS: 3, StopGraceS: 1, ResumeMinS: 1}
	for _, path := range []string{string(job.Paths.RunDir), filepath.Join(string(job.Paths.RunDir), "cli", "skills"),
		string(job.Paths.Workspace), string(job.Paths.TempRoot), string(job.Repos[0].ClonePath), string(live)} {
		must(t, os.MkdirAll(path, 0700))
	}
	must(t, os.WriteFile(string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=step10-fixture-token\n"), 0600))
	must(t, os.WriteFile(filepath.Join(string(job.Paths.Workspace), ".faro-owner"), []byte(id), 0600))
	f := newFakePodman(t)
	f.put(t, "turn-false", string(agentTurn(t, job, true)))
	f.put(t, "turn-true", string(agentTurn(t, job, true)))
	writeJSON(t, filepath.Join(string(job.Paths.RunDir), "job.json"), job)
	must(t, os.WriteFile(filepath.Join(string(job.Paths.RunDir), "prompt.md"), []byte("Synthetic offline research prompt\n"), 0600))
	return runFixture{f, job, containerSettings{
		executable: f.executable,
		verifyPlacement: func(_ context.Context, pid int) error {
			if pid != 4242 {
				return errors.New("container PID could not be verified")
			}
			return nil
		},
	}}
}

func agentTurn(t *testing.T, job contract.Job, valid bool) []byte {
	t.Helper()
	raw := read(t, "../../testdata/claude/structured-ok.stdout.jsonl")
	lines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	var terminal map[string]json.RawMessage
	must(t, json.Unmarshal(lines[len(lines)-1], &terminal))
	if valid {
		terminal["structured_output"] = shipped.ResearchDone[json.RawMessage](t)
	}
	body, err := json.Marshal(terminal)
	must(t, err)
	return append(bytes.ReplaceAll(body, []byte("00000000-0000-4000-8000-0000000000a1"),
		[]byte(job.Spec.Agent.Session.SessionID)), '\n')
}

func (f runFixture) execute(t *testing.T) error {
	t.Helper()
	deps := worker.Dependencies{Process: forbiddenHostProcess{}, Now: time.Now}
	return containerWorker(f.settings, deps).Exec(withTimeout(t), string(f.job.Paths.RunDir))
}

// AC-1 and AC-2. Two turns share a single fresh, confined container.
func TestContainerLaunchAndRepair(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		var placementCalls atomic.Int32
		verify := f.settings.verifyPlacement
		f.settings.verifyPlacement = func(ctx context.Context, pid int) error {
			if placementCalls.Add(1) == 1 && sawPodmanVerb(f.fake.calls(t), "exec") {
				t.Error("agent turn started before placement verification")
			}
			return verify(ctx, pid)
		}
		runPreparedResearch(t, f, nil, nil, func(ctx context.Context, w *worker.Worker, job contract.Job) {
			f.job = job
			f.fake.put(t, "turn-false", string(agentTurn(t, job, false)))
			f.fake.put(t, "turn-true", string(agentTurn(t, job, true)))
			f.fake.put(t, "running", runName(job.StageRunID))
			must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		})
		if placementCalls.Load() == 0 {
			t.Error("container was launched without checking its placement")
		}
		checkContainerCalls(t, f)
		checkRepairEvidence(t, f)
		if _, err := os.Stat(filepath.Join(f.fake.root, "running")); !os.IsNotExist(err) {
			t.Errorf("completed run left a live container: %v", err)
		}
	})
}

// AC-1. Each retry's container belongs to the new stage-run identity.
func TestContainerRetryStartsFresh(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		retry := contract.UUID("0193a1b2-c3d4-7e5f-8a9b-000000000022")
		f := preparedRunFor(t, retry, 2)
		// The predecessor confirmed no session; a retry asked to resume one
		// this run's CLI directory does not hold would start fresh (X-51).
		f.job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
		got := runContainerTurn(t, f, invocationFor(f.job))
		if got.Result == nil || got.Failure != nil {
			t.Fatalf("fresh retry did not complete: %+v", got.Failure)
		}
		for _, call := range f.fake.calls(t) {
			args := normalizeArgs(call)
			if args[0] == "run" || args[0] == "create" {
				checkFreshRemoval(t, f.fake.calls(t), runName(retry))
				if option(args, "--name") != runName(retry) || hasOption(args, "--label", "faro.run="+string(runID)) {
					t.Fatalf("retry reused its predecessor's identity: %q", args)
				}
				checkContainerOptions(t, f, args)
				return
			}
		}
		t.Fatal("retry launched no container")
	})
}

func checkFreshRemoval(t *testing.T, calls [][]string, name string) {
	t.Helper()
	for _, call := range calls {
		args := normalizeArgs(call)
		switch args[0] {
		case "run", "create":
			t.Fatalf("container created before forced absence-tolerant removal of %s", name)
		case "rm":
			if forcedRemove(args, name) && (slices.Contains(args, "--ignore") || option(args, "--ignore") == "true") {
				return
			}
		}
	}
	t.Fatalf("fresh run never used forced absence-tolerant removal of %s", name)
}

func checkRepairEvidence(t *testing.T, f runFixture) {
	t.Helper()
	var evidence struct{ Invocations []contract.Invocation }
	must(t, json.Unmarshal(read(t, filepath.Join(string(f.job.Paths.RunDir), "exit.json")), &evidence))
	if len(evidence.Invocations) != 2 || evidence.Invocations[1].Kind != contract.InvocationKindRepair {
		t.Fatalf("expected a recorded repair in one container, got %+v", evidence.Invocations)
	}
	read(t, filepath.Join(string(f.job.Paths.RunDir), "result.json"))
}

func checkContainerCalls(t *testing.T, f runFixture) {
	t.Helper()
	var create, turnCount, preRemove, starts int
	var provisioning []string
	for _, call := range f.fake.calls(t) {
		args := normalizeArgs(call)
		switch args[0] {
		case "run", "create":
			provisioning, create = args, create+1
			if args[0] == "run" {
				starts++
				if slices.Contains(args, "-d") || slices.Contains(args, "--detach") {
					t.Error("container started detached from lease supervisor")
				}
			}
		case "start":
			starts++
			if !slices.Contains(args, "--attach") && !slices.Contains(args, "-a") {
				t.Error("container start did not attach")
			}
		case "rm":
			if create == 0 && forcedRemove(args, runName(f.job.StageRunID)) {
				preRemove++
			}
		case "exec":
			turnCount++
			if !slices.ContainsFunc(args, func(arg string) bool { return matchesFakeContainer(runName(f.job.StageRunID), arg) }) ||
				slices.Contains(args, "--privileged") {
				t.Errorf("turn did not use the isolated run container: %q", args)
			}
			if turnCount == 2 && option(args, "--resume") != f.job.Spec.Agent.Session.SessionID {
				t.Errorf("repair did not resume the confirmed session: %q", args)
			}
		}
	}
	if create != 1 || starts != 1 || turnCount != 2 || preRemove != 1 {
		t.Fatalf("container create/start/exec/pre-remove = %d/%d/%d/%d, want 1/1/2/1", create, starts, turnCount, preRemove)
	}
	checkContainerOptions(t, f, provisioning)
}

func normalizeArgs(args []string) []string {
	if len(args) > 1 && args[0] == "container" {
		return args[1:]
	}
	return args
}

func forcedRemove(args []string, target string) bool {
	return (slices.Contains(args, "-f") || slices.Contains(args, "--force")) && slices.Contains(args, target)
}

func checkContainerOptions(t *testing.T, f runFixture, args []string) {
	t.Helper()
	for key, expected := range map[string]string{
		"--name": runName(f.job.StageRunID), "--runtime": "crun", "--cgroups": "disabled",
		"--userns": "keep-id", "--cap-drop": "all",
	} {
		if !strings.EqualFold(option(args, key), expected) {
			t.Errorf("%s must be %q in %q", key, expected, args)
		}
	}
	checkDefaultNetwork(t, args)
	if !slices.Contains(args, image) || !slices.Contains(args, "--read-only") ||
		!hasOption(args, "--security-opt", "no-new-privileges", "no-new-privileges=true") {
		t.Errorf("missing pinned image, read-only rootfs or no-new-privileges: %q", args)
	}
	// Faro names its own init (the check container does the same), so a stale image entrypoint never runs.
	if ep := option(args, "--entrypoint"); ep != "" && ep != "/usr/bin/tini" {
		t.Errorf("entrypoint %q, want Faro's own /usr/bin/tini in %q", ep, args)
	}
	for _, flag := range []string{"--privileged", "--cap-add", "--device", "--volumes-from", "--env-host", "--mount-all"} {
		if slices.Contains(args, flag) || option(args, flag) != "" {
			t.Errorf("unexpected isolation override %s in %q", flag, args)
		}
	}
	tmp := option(args, "--tmpfs")
	if target, opts, _ := strings.Cut(tmp, ":"); target != "/tmp" || !boundedSize(opts) {
		t.Errorf("expected bounded /tmp tmpfs, got %q", tmp)
	}
	checkMounts(t, f, args)
}

func hasOption(args []string, key string, want ...string) bool {
	return slices.ContainsFunc(values(args, key), func(got string) bool { return slices.Contains(want, got) })
}

func values(args []string, key string) []string {
	var out []string
	for i := range args {
		if arg := args[i]; arg == key || strings.HasPrefix(arg, key+"=") {
			out = append(out, option(args[i:], key))
		}
	}
	return out
}

func boundedSize(options string) bool {
	for field := range strings.SplitSeq(options, ",") {
		value, ok := strings.CutPrefix(field, "size=")
		if ok && value != "" {
			unit := value[len(value)-1]
			if strings.ContainsRune("kKmMgG", rune(unit)) {
				value = value[:len(value)-1]
			}
			n, err := strconv.ParseUint(value, 10, 64)
			return err == nil && n > 0
		}
	}
	return false
}

func checkMounts(t *testing.T, f runFixture, args []string) {
	t.Helper()
	cliDir := filepath.Join(string(f.job.Paths.RunDir), "cli")
	skillsDir := filepath.Join(cliDir, "skills")
	allowed := map[string]bool{
		string(f.job.Paths.Workspace): true,
		cliDir:                        false,
		skillsDir:                     true,
		filepath.Join(string(f.job.Paths.RunDir), "prompt.md"): true,
	}
	for _, repo := range f.job.Repos {
		store := objectStore(repo)
		allowed[store] = true
		if !hasOption(args, "--volume", store+":"+store+":ro") {
			t.Errorf("no read-only object store at %s in %q", store, args)
		}
	}
	seen := map[string]bool{}
	check := func(source string, ro bool) {
		needRO, ok := allowed[source]
		if !ok || (needRO && !ro) {
			t.Errorf("unexpected or writable mount source %q (%v)", source, ro)
		}
		seen[source] = true
	}
	for _, key := range []string{"--volume", "-v"} {
		for _, value := range values(args, key) {
			src, rest, _ := strings.Cut(value, ":")
			_, opts, _ := strings.Cut(rest, ":")
			check(src, slices.Contains(strings.Split(opts, ","), "ro"))
		}
	}
	for _, value := range values(args, "--mount") {
		src, ro := bindOptions(value)
		check(src, ro)
	}
	for _, source := range []string{string(f.job.Paths.Workspace), cliDir, skillsDir} {
		if !seen[source] {
			t.Errorf("approved source %q was not mounted", source)
		}
	}
}

func bindOptions(value string) (string, bool) {
	var src string
	var ro bool
	for field := range strings.SplitSeq(value, ",") {
		key, val, _ := strings.Cut(field, "=")
		switch key {
		case "source", "src":
			src = val
		case "ro", "readonly":
			ro = val == "" || val == "true"
		}
	}
	return src, ro
}

// AC-3. Unverifiable launch prerequisites never reach an agent turn.
// INV-3
func TestContainerRefusesUnverifiedIsolation(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, condition := range []string{"rootful", "wrong-runtime", "invalid-info", "unpinned-image", "wrong-cgroup", "stale-remove-fails"} {
			t.Run(condition, func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				breakIsolation(t, &f, condition)
				if err := f.execute(t); err == nil || strings.Contains(err.Error(), "agent reached host process") {
					t.Errorf("expected fail-closed container refusal, got %v", err)
				}
				for _, call := range f.fake.calls(t) {
					args := normalizeArgs(call)
					if args[0] == "exec" || (condition != "wrong-cgroup" && (args[0] == "run" || args[0] == "start")) {
						t.Errorf("refused launch executed %q", args)
					}
				}
				assertNoResult(t, f)
				if _, err := os.Stat(filepath.Join(f.fake.root, "running")); !os.IsNotExist(err) {
					t.Errorf("refused launch left a running container: %v", err)
				}
			})
		}
	})
}

func breakIsolation(t *testing.T, f *runFixture, condition string) {
	t.Helper()
	switch condition {
	case "rootful":
		f.fake.put(t, "info", `{"host":{"security":{"rootless":false},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}`)
	case "wrong-runtime":
		f.fake.put(t, "info", `{"host":{"security":{"rootless":true},"ociRuntime":{"name":"runc"},"cgroupVersion":"v2"}}`)
	case "invalid-info":
		f.fake.put(t, "info", `{"host":{"security":{},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}`)
	case "unpinned-image":
		f.job.Spec.Agent.Image = "localhost/faro-fixture:latest"
		writeJSON(t, filepath.Join(string(f.job.Paths.RunDir), "job.json"), f.job)
	case "wrong-cgroup":
		f.settings.verifyPlacement = func(context.Context, int) error { return errors.New("outside lease unit") }
	case "stale-remove-fails":
		f.fake.put(t, "refuse-rm", "")
	}
}

func assertNoResult(t *testing.T, f runFixture) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(string(f.job.Paths.RunDir), "result.json")); !os.IsNotExist(err) {
		t.Errorf("refused run published result.json: %v", err)
	}
}

// Round 2 AC-3. Placement is a prerequisite, even when a verifier would
// accept the PID blindly. A failed attached start must surface its cause.
// INV-3
func TestContainerRequiresVerifiedPlacement(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, name := range []string{"missing-verifier", "zero-pid", "attached-start-failed"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				var verifiedZero atomic.Bool
				f.fake.put(t, "running", runName(f.job.StageRunID))
				switch name {
				case "missing-verifier":
					f.settings.verifyPlacement = nil
				case "zero-pid":
					entry := inspectListing(containerListing(runID))
					entry.State.Running = true
					writeJSON(t, filepath.Join(f.fake.root, "inspection"), []containerInspection{entry})
					f.settings.verifyPlacement = func(_ context.Context, pid int) error {
						verifiedZero.Store(pid <= 0)
						return nil
					}
				case "attached-start-failed":
					f.fake.put(t, "refuse-start", "")
				}
				runtime := containerRuntime(f)
				_, err := runtime.Run(withTimeout(t), invocationFor(f.job))
				if err == nil {
					t.Errorf("container allowed a turn with %s", name)
				}
				if verifiedZero.Load() {
					t.Error("placement verifier received a nonpositive container PID")
				}
				calls := f.fake.calls(t)
				if name == "attached-start-failed" &&
					(err == nil || !strings.Contains(err.Error(), "fixture refused attached start")) {
					t.Errorf("attached start's error was lost: %v", err)
				}
				for _, args := range calls {
					if normalizeArgs(args)[0] == "exec" {
						t.Errorf("container ran an agent with %s", name)
					}
				}
				for _, state := range []string{"running", "created"} {
					if _, err := os.Stat(filepath.Join(f.fake.root, state)); err == nil &&
						(name != "missing-verifier" || sawPodmanVerb(calls, "start", "create", "run")) {
						t.Errorf("failed launch left a %s container", state)
					}
				}
				must(t, runtime.Close(t.Context(), f.job))
			})
		}
	})
}

func sawPodmanVerb(calls [][]string, verbs ...string) bool {
	return slices.ContainsFunc(calls, func(args []string) bool { return slices.Contains(verbs, normalizeArgs(args)[0]) })
}

// No research turn denies a tool, a repair included, and no host proxy variable reaches a turn by an explicit
// --env. Podman receives no implicit tmpfs: the bounded /tmp is the container's whole writable temp space.
func TestResearchTurnsKeepTheContainerDefaults(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		const proxyCanary = "http://host-proxy.example.invalid:3128"
		f.settings.environ = environWith(map[string]string{
			"HTTP_PROXY": proxyCanary, "HTTPS_PROXY": proxyCanary, "no_proxy": "host-only.example.invalid",
		})
		runPreparedResearch(t, f, nil, nil, func(ctx context.Context, w *worker.Worker, job contract.Job) {
			f.job = job
			f.fake.put(t, "turn-false", string(agentTurn(t, job, false)))
			f.fake.put(t, "turn-true", string(agentTurn(t, job, true)))
			f.fake.put(t, "running", runName(job.StageRunID))
			must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		})
		checkRepairEvidence(t, f)
		var turns, launches int
		for _, call := range f.fake.calls(t) {
			args := normalizeArgs(call)
			switch args[0] {
			case "create", "run":
				launches++
				if !slices.Contains(args, "--read-only-tmpfs=false") {
					t.Error("container must explicitly set --read-only-tmpfs=false")
				}
				tmpfs := values(args, "--tmpfs")
				if len(tmpfs) != 1 || !strings.HasPrefix(tmpfs[0], "/tmp:") || !boundedSize(strings.TrimPrefix(tmpfs[0], "/tmp:")) {
					t.Errorf("container tmpfs = %q, want only the explicit bounded /tmp", tmpfs)
				}
			case "exec":
				turns++
				if denied := toolArgs(args, "--disallowedTools"); len(denied) != 0 || slices.Contains(args, "--disallowed-tools") {
					t.Errorf("research turn %d denies tools %q", turns, denied)
				}
			}
			for _, v := range values(args, "--env") {
				if strings.Contains(v, proxyCanary) || strings.Contains(v, "host-only.example.invalid") {
					t.Errorf("%s forwarded a host proxy variable: %q", args[0], v)
				}
				key, _, assigned := strings.Cut(v, "=")
				if !assigned && strings.HasSuffix(strings.ToLower(key), "_proxy") {
					t.Errorf("%s requested host proxy inheritance: %q", args[0], v)
				}
			}
		}
		if launches != 1 || turns != 2 {
			t.Errorf("observed %d launches and %d turns, want one launch with initial and repair turns", launches, turns)
		}
	})
}

// toolArgs is every tool a flag lists, inline (--flag=a,b) or as the arguments after it up to the next flag.
func toolArgs(args []string, flag string) []string {
	var tools []string
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	}
	for i, arg := range args {
		if value, inline := strings.CutPrefix(arg, flag+"="); inline {
			tools = append(tools, split(value)...)
			continue
		}
		if arg != flag {
			continue
		}
		for _, next := range args[i+1:] {
			if strings.HasPrefix(next, "-") {
				break
			}
			tools = append(tools, split(next)...)
		}
	}
	return tools
}

// checkDefaultNetwork fails a container create that chooses a network: every container gets Podman's default
// rootless one.
func checkDefaultNetwork(t *testing.T, args []string) {
	t.Helper()
	for _, flag := range []string{"--network", "--net"} {
		if slices.Contains(args, flag) || option(args, flag) != "" {
			t.Errorf("container create chooses a network with %s: %q", flag, args)
		}
	}
}

// The container image is the job's: two runs whose jobs name different digest-pinned images each create their
// container from their own, and a job naming an image by tag is refused before any container command.
func TestContainerLaunchesTheJobsImage(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		other := "localhost/faro-other@sha256:" + strings.Repeat("f", 64)
		for n, want := range []string{image, other} {
			f := preparedRunFor(t, contract.UUID("0193a1b2-c3d4-7e5f-8a9b-00000000003"+strconv.Itoa(n)), 1)
			f.job.Spec.Agent.Image = want
			writeJSON(t, filepath.Join(string(f.job.Paths.RunDir), "job.json"), f.job)
			_ = f.execute(t)
			var created []string
			for _, call := range f.fake.calls(t) {
				if args := normalizeArgs(call); args[0] == "run" || args[0] == "create" {
					created = args
				}
			}
			if created == nil {
				t.Fatalf("job %d: no container was created", n)
			}
			for _, img := range []string{image, other} {
				if slices.Contains(created, img) != (img == want) {
					t.Errorf("job %d naming %s created %q", n, want, created)
				}
			}
		}
		f := preparedRun(t)
		breakIsolation(t, &f, "unpinned-image")
		if err := f.execute(t); err == nil {
			t.Fatal("a job naming an image by tag launched")
		}
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("a job naming an image by tag reached a container command")
		}
	})
}

func TestAgentMountsOnlyTheStoresItsCheckoutBorrows(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, kind := range []contract.WorkspaceKind{contract.WorkspaceKindRoMainSet, contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir} {
			f := preparedRun(t)
			f.job.WorkspaceKind = kind
			second := f.job.Repos[0]
			second.RepoID, second.ClonePath = "another", contract.AbsPath(shortDir(t))
			f.job.Repos = append(f.job.Repos, second)
			if got := runContainerTurn(t, f, invocationFor(f.job)); got.Result == nil {
				t.Fatalf("%s: turn failed: %+v", kind, got.Failure)
			}
			args := created(t, f)
			for _, repo := range f.job.Repos {
				store := objectStore(repo)
				if kind == contract.WorkspaceKindRoMainSet {
					if !hasOption(args, "--volume", store+":"+store+":ro") {
						t.Errorf("no read-only mount at %s in %q", store, args)
					}
				} else if _, ok := bindMounts(args)[store]; ok {
					t.Errorf("%s without a checkout mounts %s", kind, store)
				}
			}
		}
	})
}
