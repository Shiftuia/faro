//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/internal/fakebin"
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
    printf '[]\n';;
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  create)
    printf '%s\n' "$@" > "$state/create-args"
    [ "${2:-}" = "--name" ]
    printf '%s\n' "$3" > "$state/container"
    for arg do
      case "$arg" in
        *FARO_MODEL_PROXY_SOCKET*|*model.sock*|--network|--network=*)
          echo "fake podman: a container takes the default network and no model proxy" >&2; exit 78;;
      esac
    done;;
  start)
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fixture-container-id","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{}}}]\n' "$running";;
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
      printf 'fail\n' >> "$state/rm-failures"
      echo "fixture removal refused while model is still running" >&2
      exit 79
    fi
    /bin/rm -f "$state/running" "$state/container" "$state/work-alive";;
  image)
    [ "$2" = exists ];;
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
if [ -f "$state/hold-turn" ]; then
  printf '{"type":"system","subtype":"init","session_id":"%s"}\n' "$session"
  : > "$state/in-turn"
  exec /bin/sleep 30
fi
if [ -f "$state/write-transcript" ] && [ -n "${CLAUDE_CONFIG_DIR-}" ]; then
  mangled=$(printf '%s' "$PWD" | /usr/bin/tr '/.' '\055\055')
  tdir="$CLAUDE_CONFIG_DIR/projects/$mangled"
  /bin/mkdir -p -m 700 "$tdir"
  umask 077
  /bin/cat "$state/write-transcript" >> "$tdir/$session.jsonl"
fi
result=$(/bin/cat "$state/model-result")
printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$session" "$result"
/bin/rm -f "$state/work-alive"
`

func installFakePodman(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	fixtureMust(t, os.MkdirAll(bin, 0700))
	path := filepath.Join(bin, "podman")
	fixtureMust(t, fakebin.Write(path, []byte(fakePodmanProgram), 0700))
	fixtureMust(t, fakebin.Write(filepath.Join(bin, "model-fixture"), []byte(fakeModelProgram), 0700))
	t.Cleanup(func() { fixtureMust(t, os.RemoveAll(filepath.Join(dir, "running"))) })
	result := researchDoneResult(t)
	result["status"] = "blocked"
	result["question"] = map[string]any{
		"text": "Which source should be used next?", "default_option": "read-local",
		"options": []map[string]string{{"id": "read-local", "label": "Read the local source"}},
	}
	writeFixtureFile(t, filepath.Join(dir, "model-result"), fixtureJSON(t, result))
	return path
}

func fakePodmanRuntime(t *testing.T, dir string) *podman.Runtime {
	t.Helper()
	return podman.New(podman.Settings{
		Executable: installFakePodman(t, dir),
		VerifyPlacement: func(_ context.Context, pid int) error {
			if pid != 4242 {
				return fmt.Errorf("unexpected fixture PID %d", pid)
			}
			return nil
		},
	})
}
