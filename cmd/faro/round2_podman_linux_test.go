//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const fakePodmanProgram = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
printf '%s\n' "$1" >> "$state/podman-calls"
{
  printf 'CALL:'
  for a in "$@"; do printf ' %s' "$a"; done
  printf '\n'
} >> "$state/podman-argv"
case "$1" in
  ps)
    if [ -f "$state/inventory" ]; then /bin/cat "$state/inventory"; else printf '[]\n'; fi;;
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  create)
    printf '%s\n' "$@" > "$state/create-args"
    [ "${2:-}" = "--name" ]
    printf '%s\n' "$3" > "$state/container"
    for arg do
      case "$arg" in
        faro.run=*) printf '%s\n' "${arg#*=}" > "$state/container-run";;
        FARO_MODEL_PROXY_SOCKET=*) printf '%s\n' "${arg#*=}" > "$state/bridge-socket";;
        --env=FARO_MODEL_PROXY_SOCKET=*) printf '%s\n' "${arg#--env=FARO_MODEL_PROXY_SOCKET=}" > "$state/bridge-socket";;
      esac
    done;;
  start)
    if [ -f "$state/require-bridge" ]; then
      [ -r "$state/bridge-socket" ] && [ -S "$(/bin/cat "$state/bridge-socket")" ] ||
        { echo "fake image entrypoint has no literal model proxy socket" >&2; exit 78; }
    fi
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    if [ -f "$state/inventory-inspect" ]; then /bin/cat "$state/inventory-inspect"; exit 0; fi
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fixture-container-id","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{"faro.run":"%s","faro.instance":"0193a5d0-0001-7000-8000-00000000fa23"}}}]\n' "$running" "$(/bin/cat "$state/container-run")";;
  container)
    [ "$2" = "exists" ] && [ -f "$state/container" ];;
  exec)
    [ -f "$state/running" ]
    printf '%s\n' "$@" > "$state/exec-args"
    shift
    workdir=
    cfgdir=
    passed_oauth=0
    oauth_val=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --interactive|-i) shift;;
        --workdir|-w) workdir="$2"; shift 2;;
        --workdir=*) workdir="${1#--workdir=}"; shift;;
        --env|-e)
          ev="$2"; shift 2
          case "$ev" in
            CLAUDE_CONFIG_DIR=*) cfgdir="${ev#CLAUDE_CONFIG_DIR=}";;
            CLAUDE_CODE_OAUTH_TOKEN) passed_oauth=1; oauth_val="${CLAUDE_CODE_OAUTH_TOKEN-}";;
            CLAUDE_CODE_OAUTH_TOKEN=*) passed_oauth=1; oauth_val="${ev#CLAUDE_CODE_OAUTH_TOKEN=}";;
          esac;;
        --env=*)
          ev="${1#--env=}"; shift
          case "$ev" in
            CLAUDE_CONFIG_DIR=*) cfgdir="${ev#CLAUDE_CONFIG_DIR=}";;
            CLAUDE_CODE_OAUTH_TOKEN) passed_oauth=1; oauth_val="${CLAUDE_CODE_OAUTH_TOKEN-}";;
            CLAUDE_CODE_OAUTH_TOKEN=*) passed_oauth=1; oauth_val="${ev#CLAUDE_CODE_OAUTH_TOKEN=}";;
          esac;;
        *) break;;
      esac
    done
    [ "$1" = "$(/bin/cat "$state/container")" ] && [ "$2" = "claude" ]
    shift 2
    if [ -n "$workdir" ] && [ -d "$workdir" ]; then cd "$workdir"; fi
    if [ "$passed_oauth" = 1 ]; then
      export CLAUDE_CODE_OAUTH_TOKEN="$oauth_val"
    else
      unset CLAUDE_CODE_OAUTH_TOKEN || true
    fi
    if [ -n "$cfgdir" ]; then
      export CLAUDE_CONFIG_DIR="$cfgdir"
    else
      unset CLAUDE_CONFIG_DIR || true
    fi
    exec "$bin/model-fixture" "$@";;
  rm)
    if [ -f "$state/work-alive" ] && [ -f "$state/fail-removal" ]; then
      echo "fixture removal refused while model is still running" >&2
      exit 79
    fi
    /bin/rm -f "$state/running" "$state/container" "$state/work-alive";;
  *) exit 125;;
esac
`

const fakeModelProgram = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
session=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --session-id|--resume) session="$2"; shift 2;;
    *) shift;;
  esac
done
[ -n "$session" ]
printf '%s\n' "$session" >> "$state/model-turns"
printf '%s' "${CLAUDE_CONFIG_DIR-}" > "$state/model-cli-dir"
printf '%s' "${CLAUDE_CODE_OAUTH_TOKEN-}" > "$state/model-oauth-token"
/bin/cat > "$state/model-prompt"
: > "$state/work-alive"
if [ -f "$state/write-transcript" ] && [ -n "${CLAUDE_CONFIG_DIR-}" ]; then
  mangled=$(printf '%s' "$PWD" | /usr/bin/tr '/.' '\055\055')
  tdir="$CLAUDE_CONFIG_DIR/projects/$mangled"
  /bin/mkdir -p -m 700 "$tdir"
  umask 077
  /bin/cat "$state/write-transcript" >> "$tdir/$session.jsonl"
fi
if [ -f "$state/invalid-result" ]; then
  result='{}'
else
  result=$(/bin/cat "$state/model-result")
fi
printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$session" "$result"
if [ -f "$state/hold-after-terminal" ]; then
  exec /bin/sleep 30
fi
/bin/rm -f "$state/work-alive"
`

func installRound2Podman(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	round2Must(t, os.MkdirAll(bin, 0700))
	path := filepath.Join(bin, "podman")
	round2Must(t, os.WriteFile(path, []byte(fakePodmanProgram), 0700))
	round2Must(t, os.WriteFile(filepath.Join(bin, "model-fixture"), []byte(fakeModelProgram), 0700))
	t.Cleanup(func() { round2Must(t, os.RemoveAll(filepath.Join(dir, "running"))) })
	result := round2Example[map[string]any](t, "result.research.done")
	result["status"] = "blocked"
	result["question"] = map[string]any{
		"text": "Which source should be used next?", "default_option": "read-local",
		"options": []map[string]string{{"id": "read-local", "label": "Read the local source"}},
	}
	round2Write(t, filepath.Join(dir, "model-result"), round2JSON(t, result))
	return path
}

func round2Runtime(t *testing.T, dir string) (*podman.Runtime, string) {
	t.Helper()
	socket := filepath.Join(dir, "model.sock")
	listener, err := net.Listen("unix", socket)
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, listener.Close()) })
	return podman.New(podman.Settings{
		Image: testImage, Executable: installRound2Podman(t, dir), ProxySocket: socket,
		InstanceID: testInstance, DeploymentID: testDeployment,
		VerifyPlacement: func(_ context.Context, pid int) error {
			if pid != 4242 {
				return fmt.Errorf("unexpected fixture PID %d", pid)
			}
			return nil
		},
	}), socket
}

func round2Invocation(job contract.Job) worker.Invocation {
	return worker.Invocation{Job: job, RunnerID: "claude", CredentialMode: "subscription", Stdin: []byte("Fixture prompt.\n")}
}

func TestStep10bPodmanProxySocketAtCreate(t *testing.T) {
	dir := round2ShortDir(t)
	runtime, socket := round2Runtime(t, dir)
	job := round2Job(t, dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		round2Must(t, runtime.Close(ctx, job))
	})
	got, err := runtime.Run(t.Context(), round2Invocation(job))
	round2Must(t, err)
	if got.Result == nil {
		t.Fatalf("fake container was not run to completion: %+v", got.Failure)
	}
	args := strings.Split(string(round2Read(t, filepath.Join(dir, "create-args"))), "\n")
	bridge, mount := false, false
	for i, arg := range args[:len(args)-1] {
		bridge = bridge || (arg == "--env" && args[i+1] == "FARO_MODEL_PROXY_SOCKET="+socket)
		mount = mount || (arg == "--volume" && args[i+1] == socket+":"+socket)
		if arg == "--env=FARO_MODEL_PROXY_SOCKET="+socket {
			bridge = true
		}
	}
	if !bridge || !mount || slices.Contains(args, "FARO_MODEL_PROXY_SOCKET") {
		t.Errorf("container create must pass the mounted socket as a literal FARO_MODEL_PROXY_SOCKET value, literal=%t mount=%t", bridge, mount)
	}
}

func TestStep10bPodmanInterruptedTeardownAndRepair(t *testing.T) {
	t.Run("failed-removal", func(t *testing.T) {
		dir := round2ShortDir(t)
		runtime, _ := round2Runtime(t, dir)
		job := round2Job(t, dir)
		job.Timeouts.ExitGraceS = 1
		round2Write(t, filepath.Join(dir, "hold-after-terminal"), nil)
		round2Write(t, filepath.Join(dir, "fail-removal"), nil)
		out, err := runtime.Run(t.Context(), round2Invocation(job))
		_, stillAlive := os.Stat(filepath.Join(dir, "work-alive"))
		if stillAlive == nil && (err == nil || !strings.Contains(err.Error(), "remov")) {
			t.Errorf("exit grace returned without confirming or surfacing teardown failure: watchdog=%q error=%v", out.Watchdog, err)
		} else if stillAlive != nil && !errors.Is(stillAlive, os.ErrNotExist) {
			t.Fatal(stillAlive)
		}
		if len(strings.Fields(string(round2Read(t, filepath.Join(dir, "model-turns"))))) != 1 {
			t.Error("fixture did not run exactly one synthetic model turn")
		}
	})
	t.Run("successful-removal-suppresses-repair", func(t *testing.T) {
		dir := round2ShortDir(t)
		runtime, _ := round2Runtime(t, dir)
		job := round2Job(t, dir)
		job.Timeouts.ExitGraceS = 1
		job.Spec.Agent.Permissions = []contract.Permission{}
		runDir := string(job.Paths.RunDir)
		round2Write(t, filepath.Join(runDir, "job.json"), round2JSON(t, job))
		round2Write(t, filepath.Join(runDir, "prompt.md"), []byte("Fixture prompt.\n"))
		round2Write(t, filepath.Join(dir, "invalid-result"), nil)
		round2Write(t, filepath.Join(dir, "hold-after-terminal"), nil)
		w := worker.New(worker.Dependencies{
			Process: claude.New(), AgentRuntime: runtime, Now: time.Now, Rules: resultRules,
		})
		err := w.Exec(t.Context(), runDir)
		var exit struct {
			Watchdog    worker.Watchdog
			Invocations []contract.Invocation
			Failure     *contract.EventPayloadStageRunEndedFailure
		}
		round2Must(t, json.Unmarshal(round2Read(t, filepath.Join(runDir, "exit.json")), &exit))
		if exit.Watchdog != worker.WatchdogExitGrace || len(exit.Invocations) != 1 || !exit.Invocations[0].TerminalEvent {
			t.Fatalf("fixture did not retain first-turn exit grace evidence: %+v, Exec: %v", exit, err)
		}
		if err != nil || exit.Failure == nil || exit.Failure.Class != contract.FailureClassInvalidOutput {
			t.Errorf("closed container should leave one invalid_output outcome without a repair: failure=%+v, Exec=%v", exit.Failure, err)
		}
		if _, err := os.Stat(filepath.Join(runDir, "inv-2.stdout")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("worker opened an invocation stream for a repair after exit grace: %v", err)
		}
	})
}

func TestStep10bSweepRejectsInvalidDeployment(t *testing.T) {
	for _, deployment := range []contract.UUID{"", "not-a-deployment", "0193a5d0-0001-4000-8000-00000000fa22"} {
		t.Run("deployment="+string(deployment), func(t *testing.T) {
			dir := round2ShortDir(t)
			executable := installRound2Podman(t, dir)
			labels := map[string]string{
				"faro.run": "0193a5d0-0001-7000-8000-00000000fa24", "faro.instance": testInstance,
			}
			if deployment != "" {
				labels["faro.deployment"] = string(deployment)
			}
			round2Write(t, filepath.Join(dir, "inventory"), round2JSON(t, []any{map[string]any{"ID": "outside", "Labels": labels}}))
			round2Write(t, filepath.Join(dir, "inventory-inspect"), round2JSON(t, []any{
				map[string]any{"Id": "outside", "Config": map[string]any{"Labels": labels}},
			}))
			runtime := podman.New(podman.Settings{Executable: executable, DeploymentID: deployment})
			lookedUp := false
			err := runtime.Sweep(t.Context(), func(context.Context, contract.UUID) (bool, error) {
				lookedUp = true
				return false, nil
			})
			calls, readErr := os.ReadFile(filepath.Join(dir, "podman-calls"))
			if err == nil || lookedUp || !errors.Is(readErr, os.ErrNotExist) {
				t.Errorf("invalid deployment must be refused before inventory: error=%v ownership lookup=%t calls=%q", err, lookedUp, calls)
			}
		})
	}
}
