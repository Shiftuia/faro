//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/godbus/dbus/v5"
)

// AC-1 exercises isolated Git over the production worker and a simulated HTTPS
// transport. The command invoked by Git's credential subsystem is the canary.
func TestGitCredentialHelperOnlyForRemoteAccess(t *testing.T) {
	const remote = "https://github.com/Shiftuia/faro-pilot-fixture.git"
	f := newServeFixture(t)
	f.changePilotConfig(t, func(cfg map[string]any) {
		pilotRepoConfig(cfg)["remote"] = remote
		cfg["git"] = map[string]any{"credential_helper": f.path("bin/git-credential-fixture") + " fixture"}
	})
	serveGit(t, f.path("repo"), "remote", "set-url", "origin", remote)
	installPilotPrivateGit(t, f, remote)
	client, _ := startPilotResearch(t, f, nil)
	task := pilotSubmit(t, client)
	f.checkCheckout(t, pilotSucceededWorkspace(t, f, client, task))

	// Intake reads the repo's contract at its main branch (one fetch), then the run pins it (a second): remote access only.
	if got := readOptional(f.path("credential-called")); got != "get\nget\n" {
		t.Errorf("explicit helper calls = %q, want one credential get at intake and one at the run's pin", got)
	}
	if _, err := os.Stat(f.path("helper-on-local-operation")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Git helper leaked into a local operation: %s", readOptional(f.path("helper-on-local-operation")))
	}

	t.Run("relative-helper-rejected", func(t *testing.T) {
		bad := newServeFixture(t)
		installFakePodman(t, bad.root)
		bad.changePilotConfig(t, func(cfg map[string]any) {
			cfg["git"] = map[string]any{"credential_helper": "gh auth git-credential"}
		})
		bin := faroExecutable(t, bad.root)
		ctx := liveContext(t)
		cmd := exec.CommandContext(ctx, bin, "serve")
		cmd.Env = bad.environment()
		raw, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() <= 0 ||
			!strings.Contains(string(raw), "credential_helper") || !strings.Contains(string(raw), "serve_failed") {
			t.Errorf("serve failed to reject relative git.credential_helper: error=%v, output=%s", err, raw)
		}
		for _, name := range []string{"data/faro.db", "api/faro.sock"} {
			if _, err := os.Lstat(bad.path(name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("startup reached %s with a relative git.credential_helper: %v", name, err)
			}
		}
	})
}

func installPilotPrivateGit(t *testing.T, f serveFixture, remote string) {
	t.Helper()
	git, err := os.Readlink(f.path("bin/git"))
	fixtureMust(t, err)
	fixtureMust(t, os.Remove(f.path("bin/git")))
	pilotExecutable(t, f.path("bin/git-credential-fixture"), `#!/bin/sh
[ "$1" = fixture ] && [ "$2" = get ] || exit 1
while IFS= read -r field && [ -n "$field" ]; do :; done
printf '%s\n' "$2" >> "${0%/bin/*}/credential-called"
printf 'username=fixture\npassword=fixture-placeholder\n'
`)
	pilotExecutable(t, f.path("bin/git"), fmt.Sprintf(`#!/bin/sh
root=${0%%/bin/git}
real=%q
remote=%q
helper=
verb=
for arg do
  case "$arg" in
    credential.helper=*) helper=${arg#credential.helper=} ;;
    fetch|clone) [ -n "$verb" ] || verb=$arg ;;
  esac
done
if [ -z "$verb" ]; then
  if [ -n "$helper" ]; then printf '%%s\n' "$*" >> "$root/helper-on-local-operation"; fi
  exec "$real" "$@"
fi
# Prepare also performs a local checkout. Treat only the HTTPS operation as private.
case " $* " in
  *" $remote "*|*" origin "*) ;;
  *)
    if [ -n "$helper" ]; then printf '%%s\n' "$*" >> "$root/helper-on-local-operation"; fi
    exec "$real" "$@"
    ;;
esac
[ "$GIT_CONFIG_GLOBAL" = /dev/null ] && [ "$GIT_CONFIG_NOSYSTEM" = 1 ] &&
  [ "$GIT_TERMINAL_PROMPT" = 0 ] || exit 99
case " $* " in *" core.hooksPath=/dev/null "*) ;; *) exit 99 ;; esac
if ! printf 'protocol=https\nhost=github.com\n\n' |
  "$real" -c credential.helper= -c "credential.helper=$helper" credential fill >/dev/null 2>&1
then
  printf "fatal: could not read Username for '%%s': terminal prompts disabled\n" "$remote" >&2
  exit 128
fi
exec "$real" -c "url.file://$root/remote.insteadOf=$remote" "$@"
`, git, remote))
}

// AC-1 distinguishes the declared remote from an origin that fetches a different commit.
func TestGitFetchUsesConfiguredRemote(t *testing.T) {
	f := newServeFixture(t)
	repo := f.path("repo")
	writeFixtureFile(t, f.path("repo/fixture.txt"), []byte("Unrelated origin evidence.\n"))
	serveGit(t, repo, "commit", "-qam", "diverge origin")
	serveGit(t, repo, "clone", "--bare", "--no-hardlinks", ".", f.path("unrelated"))
	serveGit(t, repo, "remote", "set-url", "origin", f.path("unrelated"))

	client, _ := startPilotResearch(t, f, nil)
	f.checkCheckout(t, pilotSucceededWorkspace(t, f, client, pilotSubmit(t, client)))
	if got := serveGit(t, repo, "remote", "get-url", "origin"); got != f.path("unrelated") {
		t.Errorf("Faro changed the clone's origin: %q", got)
	}
}

// AC-2 exercises a configured path with no clone at daemon startup.
func TestGitCreatesMissingClone(t *testing.T) {
	f := newServeFixture(t)
	fixtureMust(t, os.Rename(f.path("repo"), f.path("prior-clone")))
	client, _ := startPilotResearch(t, f, nil)
	workspace := pilotSucceededWorkspace(t, f, client, pilotSubmit(t, client))
	f.checkCheckout(t, workspace)
	if _, err := os.Stat(f.path("repo/.git")); err != nil {
		t.Errorf("configured path still has no clone: %v", err)
	}
}

// AC-2 gives first provisioning the same remote budget and failure
// classification as a fetch, with the local Git budget distinct in each case; a
// local step that outlives it is the host's trouble, a transient run (task 11067).
func TestGitCloneUsesFetchDeadline(t *testing.T) {
	// Each budget that must hold is 5x the blocked operation, and each blocked
	// operation that must be cut is 5x its budget, so host load cannot swap
	// which side wins.
	t.Run("slow-clone-succeeds-past-local-budget", func(t *testing.T) {
		f := pilotSlowGit(t, "clone", 1, 15, 3)
		client, _ := startPilotResearch(t, f, nil)
		f.checkCheckout(t, pilotSucceededWorkspace(t, f, client, pilotSubmit(t, client)))
		if _, err := os.Stat(f.path("slow-git-target")); err != nil {
			t.Fatalf("Prepare bypassed the slow remote clone: %v", err)
		}
	})
	t.Run("remote-deadline-classifies-and-cleans-up", func(t *testing.T) {
		f := pilotSlowGit(t, "clone", 25, 1, 5)
		client, _ := startPilotResearch(t, f, func(manager *fakeUserManager, _ string) {
			manager.start = func(string, map[string]dbus.Variant) *dbus.Error {
				t.Error("Prepare reached systemd after the remote deadline")
				return dbus.MakeFailedError(errors.New("fixture clone should have timed out"))
			}
		})
		run := pilotFirstFinishedRun(t, client, pilotSubmit(t, client))
		var class contract.FailureClass
		if run.FailureClass != nil {
			class = *run.FailureClass
		}
		if run.State != contract.StageRunStateFailed || class != contract.FailureClassGitFetchTimeout {
			t.Errorf("first run state = %s, failure class = %q, want failed with git_fetch_timeout", run.State, class)
		}
		if _, err := os.Stat(f.path("slow-git-target")); err != nil {
			t.Fatalf("Prepare did not attempt the blocked clone: %v", err)
		}
		if _, err := os.Lstat(f.path("repo")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("timed-out clone left a destination: %v", err)
		}
		destination := strings.TrimSpace(readOptional(f.path("slow-git-target")))
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("timed-out clone left its partial checkout at %s: %v", destination, err)
		}
	})
	t.Run("local-operation-keeps-local-budget", func(t *testing.T) {
		f := pilotSlowGit(t, "show-ref", 1, 25, 5)
		client, _ := startPilotResearch(t, f, nil)
		run := pilotFirstFinishedRun(t, client, pilotSubmit(t, client))
		if _, err := os.Stat(f.path("slow-git-target")); err != nil {
			t.Fatalf("Prepare did not attempt the blocked local pin lookup: %v", err)
		}
		if run.State != contract.StageRunStateFailed || run.FailureClass == nil ||
			*run.FailureClass != contract.FailureClassTransient {
			t.Errorf("the local pin lookup must time out as transient under git_s: %s\n%s",
				run.State, readOptional(f.path("faro.log")))
		}
	})
}

func pilotSlowGit(t *testing.T, verb string, gitSeconds, fetchSeconds, blockSeconds int) serveFixture {
	t.Helper()
	f := newServeFixture(t)
	if verb == "clone" {
		fixtureMust(t, os.Rename(f.path("repo"), f.path("prior-clone")))
	}
	f.changePilotConfig(t, func(cfg map[string]any) {
		timeouts := cfg["timeouts"].(map[string]any)
		timeouts["git_s"], timeouts["git_fetch_s"] = gitSeconds, fetchSeconds
	})
	git, err := os.Readlink(f.path("bin/git"))
	fixtureMust(t, err)
	fixtureMust(t, os.Remove(f.path("bin/git")))
	sleep, err := exec.LookPath("sleep")
	fixtureMust(t, err)
	mkdir, err := exec.LookPath("mkdir")
	fixtureMust(t, err)
	pilotExecutable(t, f.path("bin/git"), fmt.Sprintf(`#!/bin/sh
root=${0%%/bin/git}
for arg do
  case "$arg" in
    clone|show-ref) verb=$arg ;;
    %q) remote=1 ;;
  esac
done
if [ "$verb" = %q ] && {
  { [ "$verb" = clone ] && [ "$remote" = 1 ]; } ||
  { [ "$verb" = show-ref ] && [ "$PWD" = "$root/repo" ]; }
}; then
  printf '%%s\n' "$arg" > "$root/slow-git-target"
  if [ "$verb" = clone ]; then %q -p -- "$arg" || exit 99; fi
  %q %d &
  child=$!
  trap 'kill "$child"; wait "$child"; exit 143' TERM
  wait "$child" || exit 99
fi
exec %q "$@"
`, f.path("remote"), verb, mkdir, sleep, blockSeconds, git))
	return f
}

// AC-3 inspects the shipped launcher's argv on the private user manager bus.
// The unit manager does not share the daemon's PATH.
func TestSystemdExecStartUsesAbsolutePaths(t *testing.T) {
	for _, source := range []string{"daemon-PATH", "configured-override"} {
		t.Run(source, func(t *testing.T) {
			pilotCheckExecStart(t, source == "configured-override")
		})
	}
}

func pilotCheckExecStart(t *testing.T, configured bool) {
	t.Helper()
	f := newServeFixture(t)
	want := f.path("bin/hostres")
	if configured {
		want = f.path("explicit/hostres-override")
		pilotExecutable(t, want, "#!/bin/sh\nexit 97\n")
		f.changePilotConfig(t, func(cfg map[string]any) {
			cfg["hostres"].(map[string]any)["executable"] = want
		})
	}
	type launch struct {
		name string
		argv []string
		err  error
	}
	seen := make(chan launch, 1)
	client, bin := startPilotResearch(t, f, func(manager *fakeUserManager, _ string) {
		manager.start = func(name string, props map[string]dbus.Variant) *dbus.Error {
			cmd, err := fixtureCommand(props)
			if err == nil && !filepath.IsAbs(cmd.Argv[0]) {
				manager.mu.Lock()
				manager.state, manager.status, manager.result = "failed", 203, "exit-code"
				manager.mu.Unlock()
			}
			select {
			case seen <- launch{name, cmd.Argv, err}:
			default:
			}
			return nil
		}
	})
	pilotSubmit(t, client)
	got := received(t, seen, "a production ExecStart", func() string { return readOptional(f.path("faro.log")) })
	fixtureMust(t, got.err)
	if !filepath.IsAbs(got.argv[0]) {
		t.Fatalf("%s: status=203/EXEC; production ExecStart=%q", got.name, got.argv)
	}
	if len(got.argv) != 7 || !filepath.IsAbs(got.argv[3]) ||
		!slices.Equal(got.argv[:6], []string{want, "exec", "--", bin, "worker", "exec"}) {
		t.Errorf("production ExecStart = %q, want the configured broker executable and absolute Faro payload", got.argv)
	}
}

// AC-3 checks startup refusal before Faro opens its database or API listener.
func TestServeRejectsUnusableHostresExecutable(t *testing.T) {
	bin := faroExecutable(t, shortTempDir(t))
	for _, tc := range []string{"missing-on-PATH", "relative-override", "missing-override", "nonexecutable-override", "directory-override"} {
		t.Run(tc, func(t *testing.T) {
			f := newServeFixture(t)
			installFakePodman(t, f.root)
			switch tc {
			case "missing-on-PATH":
				fixtureMust(t, os.Remove(f.path("bin/hostres")))
			case "relative-override":
				f.changePilotConfig(t, func(cfg map[string]any) {
					cfg["hostres"].(map[string]any)["executable"] = "bin/hostres"
				})
			default:
				override := f.path("explicit/hostres")
				switch tc {
				case "nonexecutable-override":
					writeFixtureFile(t, override, []byte("#!/bin/sh\nexit 0\n"))
				case "directory-override":
					fixtureMust(t, os.MkdirAll(override, 0700))
				}
				f.changePilotConfig(t, func(cfg map[string]any) {
					cfg["hostres"].(map[string]any)["executable"] = override
				})
			}
			ctx := liveContext(t)
			cmd := exec.CommandContext(ctx, bin, "serve")
			cmd.Env = f.environment()
			raw, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() <= 0 ||
				!strings.Contains(string(raw), "hostres") || !strings.Contains(string(raw), "serve_failed") {
				t.Errorf("serve failed to reject unusable hostres at startup: error=%v, output=%s", err, raw)
			}
			for _, name := range []string{"data/faro.db", "api/faro.sock"} {
				if _, err := os.Lstat(f.path(name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("startup reached %s without a usable hostres: %v", name, err)
				}
			}
		})
	}
}

// AC-5 uses actual same-UID credentials, an empty bearer-client list and a gate
// whose allowed actor list contains only the configured owner.
func TestOwnerAnswersGateViaUnix(t *testing.T) {
	f := newServeFixture(t)
	f.changePilotConfig(t, func(cfg map[string]any) {
		cfg["clients"] = []any{}
		cfg["owner"] = map[string]any{"actor": "dima"}
		cfg["gates"].(map[string]any)["allowed_actors"] = map[string]any{"decision": []string{"dima"}, "failure": []string{"dima"}}
	})
	client, _ := startPilotResearch(t, f, nil)
	id := pilotSubmit(t, client)
	page := pilotRead[contract.EventsPage](t, client, "/v1/events?task="+string(id))
	if !slices.ContainsFunc(page.Items, func(event contract.EventRecord) bool {
		return event.Kind == contract.EventKindTaskSubmitted && event.Actor == (contract.Actor{Kind: contract.ActorKindHuman, ID: "dima"})
	}) {
		t.Error("task.submitted did not record the same-UID peer as human dima")
	}
	gate := pilotDecision(t, client, id)
	if !slices.Equal(gate.AllowedActors, []contract.ActorName{"dima"}) {
		t.Errorf("gate allows %v, want dima alone", gate.AllowedActors)
	}
	body := map[string]any{"schema": "faro.gate-answer.v1", "option": gate.DefaultOption, "idempotency_key": "pilot:owner-answer"}
	pilotHTTP(t, client, http.MethodPost, "/v1/gates/"+string(gate.ID)+"/answer", body, http.StatusOK)
	pilotCheckAnswer(t, client, id, gate, "dima", "")
}

// AC-6 sends a gate answer through the shipped CLI and the real Unix socket.
func TestCLIGateAnswer(t *testing.T) {
	f := newServeFixture(t)
	f.changePilotConfig(t, func(cfg map[string]any) {
		cfg["owner"] = map[string]any{"actor": "dima"}
		cfg["gates"].(map[string]any)["allowed_actors"] = map[string]any{"decision": []string{"dima"}, "failure": []string{"dima"}}
	})
	client, bin := startPilotResearch(t, f, nil)
	id := pilotSubmit(t, client)
	gate := pilotDecision(t, client, id)
	const reason = "Use the checked-out research source"
	cmd := exec.CommandContext(t.Context(), bin, "gate", "answer", string(gate.ID), string(gate.DefaultOption), "--reason", reason)
	cmd.Env = append(f.environment(), "FARO_URL=http://127.0.0.1:1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("gate answer through the Unix socket: %v\n%s", err, stderr.String())
	}
	var accepted contract.Accepted
	if err := json.Unmarshal(output, &accepted); err != nil || accepted.EventID == "" {
		t.Errorf("gate answer did not print a valid accepted response: err=%v output=%s", err, output)
	}
	pilotCheckAnswer(t, client, id, gate, "dima", reason)
}

func (f serveFixture) changePilotConfig(t *testing.T, change func(map[string]any)) {
	t.Helper()
	cfg := map[string]any{}
	_, err := toml.DecodeFile(f.configPath, &cfg)
	fixtureMust(t, err)
	change(cfg)
	var out bytes.Buffer
	fixtureMust(t, toml.NewEncoder(&out).Encode(cfg))
	writeFixtureFile(t, f.configPath, out.Bytes())
}

func pilotRepoConfig(cfg map[string]any) map[string]any {
	return cfg["repos"].([]map[string]any)[0]
}

func pilotExecutable(t *testing.T, path, script string) {
	t.Helper()
	fixtureMust(t, os.MkdirAll(filepath.Dir(path), 0700))
	fixtureMust(t, fakebin.Write(path, []byte(script), 0700))
}

func startPilotResearch(t *testing.T, f serveFixture, setup func(*fakeUserManager, string)) (*http.Client, string) {
	t.Helper()
	client, bin, _ := startPilotResearchWithFeed(t, f, nil, nil, setup)
	return client, bin
}

func startPilotResearchWithFeed(t *testing.T, f serveFixture, head *int, stream http.HandlerFunc, setup func(*fakeUserManager, string)) (*http.Client, string, func()) {
	t.Helper()
	bin := faroExecutable(t, f.root)
	installFakePodman(t, f.root)
	startFakeBrokerWithFeed(t, f.path("hostres.sock"), head, stream)
	manager := &fakeUserManager{}
	manager.start = f.launchUnit(t, manager, bin)
	if setup != nil {
		setup(manager, bin)
	}
	startFixtureBus(t, f.path("bus"), manager)
	stop := f.start(t, bin)
	client := unixClient(t, f.path("api/faro.sock"))
	eventually(t, "pilot serve (log at "+f.path("faro.log")+")", func() bool {
		status, _, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})
	return client, bin, stop
}

func pilotSubmit(t *testing.T, client *http.Client) contract.UUID {
	t.Helper()
	spec := contractExample[map[string]any](t, "task-spec.research")
	spec["idempotency_key"] = "pilot:research"
	var reply contract.IntakeResponse
	fixtureMust(t, json.Unmarshal(pilotHTTP(t, client, http.MethodPost, "/v1/tasks", spec, http.StatusCreated), &reply))
	if reply.TaskID == "" {
		t.Fatal("task submission returned no task id")
	}
	return reply.TaskID
}

func pilotHTTP(t *testing.T, client *http.Client, method, endpoint string, body any, want int) []byte {
	t.Helper()
	var input io.Reader
	if body != nil {
		input = bytes.NewReader(fixtureJSON(t, body))
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://faro"+endpoint, input)
	fixtureMust(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	fixtureMust(t, err)
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	fixtureMust(t, err)
	if res.StatusCode != want {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, endpoint, res.StatusCode, want, raw)
	}
	return raw
}

func pilotRead[T any](t *testing.T, client *http.Client, endpoint string) T {
	t.Helper()
	var result T
	fixtureMust(t, json.Unmarshal(pilotHTTP(t, client, http.MethodGet, endpoint, nil, http.StatusOK), &result))
	return result
}

func pilotSucceededWorkspace(t *testing.T, f serveFixture, client *http.Client, id contract.UUID) string {
	t.Helper()
	run := pilotFirstFinishedRun(t, client, id)
	if run.State != contract.StageRunStateSucceeded {
		failure := "unknown"
		if run.FailureClass != nil {
			failure = string(*run.FailureClass)
		}
		t.Fatalf("production Prepare and run failed (%s):\n%s", failure, readOptional(f.path("faro.log")))
	}
	return f.path("ws/" + strings.ReplaceAll(string(run.ID), "-", ""))
}

func pilotFirstFinishedRun(t *testing.T, client *http.Client, id contract.UUID) contract.StageRunRecord {
	t.Helper()
	var run contract.StageRunRecord
	eventually(t, "first pilot run to complete", func() bool {
		task := pilotRead[contract.TaskDetail](t, client, "/v1/tasks/"+string(id))
		for _, record := range task.StageRuns {
			if record.Stage == "execute" && record.Attempt == 1 {
				run = record
				return run.State == contract.StageRunStateSucceeded || run.State == contract.StageRunStateFailed
			}
		}
		return false
	})
	return run
}

func pilotDecision(t *testing.T, client *http.Client, id contract.UUID) contract.GateRecord {
	t.Helper()
	var gate contract.GateRecord
	eventually(t, "the research decision gate", func() bool {
		task := pilotRead[contract.TaskDetail](t, client, "/v1/tasks/"+string(id))
		for _, record := range task.Gates {
			if record.Kind == contract.GateKindDecision && record.State == contract.GateStateOpen {
				gate = record
				return true
			}
		}
		return false
	})
	return gate
}

func pilotCheckAnswer(t *testing.T, client *http.Client, id contract.UUID, gate contract.GateRecord, owner, reason string) {
	t.Helper()
	task := pilotRead[contract.TaskDetail](t, client, "/v1/tasks/"+string(id))
	for _, record := range task.Gates {
		if record.ID != gate.ID {
			continue
		}
		if record.State != contract.GateStateResolved || record.Answer == nil ||
			string(record.Answer.Actor.ID) != owner || record.Answer.Actor.Kind != contract.ActorKindHuman ||
			record.Answer.Option != gate.DefaultOption || (reason != "" && (record.Answer.Reason == nil || string(*record.Answer.Reason) != reason)) {
			t.Errorf("gate did not record the requested answer by %q: %+v", owner, record.Answer)
		}
		return
	}
	t.Errorf("answer removed gate %s from the task detail", gate.ID)
}
