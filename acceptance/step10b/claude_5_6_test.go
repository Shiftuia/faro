package step10b_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// claudeCodeVersion is the Claude Code CLI pin in images/agent/Containerfile required for opus/sonnet
// aliases to resolve to Claude Opus 5.6 / Sonnet 5.6 (>= 2.1.354).
const claudeCodeVersion = "2.1.355"

// AC-1 (task 81201): images/agent/Containerfile pins CLAUDE_CODE_VERSION=2.1.355 once, installs
// @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}, no other shipped image re-pins or reinstalls it,
// and no shipped image sets CLAUDE_CODE_EXTRA_BODY.
func TestAgentImagePinsClaudeCode21355ForClaude56(t *testing.T) {
	var manifest struct {
		Images map[string]struct {
			Dir       string `toml:"dir"`
			FromAgent bool   `toml:"from_agent"`
		} `toml:"images"`
	}
	_, err := toml.Decode(string(shipped.Read(t, "images/images.toml")), &manifest)
	kfix7Must(t, err)
	agent, ok := manifest.Images["agent"]
	if !ok {
		t.Fatal("images/images.toml has no [images.agent]")
	}
	recipe := string(shipped.Read(t, filepath.Join("images", agent.Dir, "Containerfile")))
	var gotVersion string
	var installsPin bool
	for line := range strings.SplitSeq(strings.ReplaceAll(recipe, "\\\n", " "), "\n") {
		inst, operands, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch inst {
		case "ARG":
			if k, v, found := strings.Cut(strings.TrimSpace(operands), "="); found && k == "CLAUDE_CODE_VERSION" {
				gotVersion = strings.Trim(v, `"'`)
			}
		case "RUN":
			if slices.Contains(strings.Fields(operands), "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}") {
				installsPin = true
			}
		}
	}
	if gotVersion != claudeCodeVersion {
		t.Errorf("images/%s/Containerfile ARG CLAUDE_CODE_VERSION = %q, want %q", agent.Dir, gotVersion, claudeCodeVersion)
	}
	if !installsPin {
		t.Errorf("images/%s/Containerfile does not install @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}", agent.Dir)
	}
	for key, row := range manifest.Images {
		raw := string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
		if strings.Contains(raw, "CLAUDE_CODE_EXTRA_BODY") {
			t.Errorf("images/%s/Containerfile references CLAUDE_CODE_EXTRA_BODY; Sonnet 5.6 rejects thinking overrides", row.Dir)
		}
		if key == "agent" {
			continue
		}
		if strings.Contains(raw, "CLAUDE_CODE_VERSION") || strings.Contains(raw, "@anthropic-ai/claude-code") {
			t.Errorf("images/%s/Containerfile overrides Claude Code; the agent image owns the pin", row.Dir)
		}
	}
}

// AC-1 (task 81201): Claude Code 2.1.355 defaults 5.6 effort to medium unless passed and Sonnet 5.6 errors
// if CLAUDE_CODE_EXTRA_BODY disables thinking. Faro must pass --effort from the route on every Claude turn
// (refusing an empty effort) and never set or inherit CLAUDE_CODE_EXTRA_BODY, even when poisoned on the host.
func TestClaudeTurnPassesRouteEffortAndNeverSetsExtraBody(t *testing.T) {
	t.Run("turn-argv-env-and-refusal", func(t *testing.T) {
		dir := t.TempDir()
		for _, model := range []contract.Key{"opus", "sonnet"} {
			for _, effort := range contract.KnownEffortValues {
				job := kfix7AgentJob(t, dir)
				job.Spec.Agent.Route.Model, job.Spec.Agent.Route.Effort = model, effort
				planned, err := claudecli.New().Turn(worker.Invocation{Job: job})
				kfix7Must(t, err)
				assertFlagValue(t, planned.Command(), "--model", string(model))
				if effort == contract.EffortNone {
					if slices.Contains(planned.Command(), "--effort") {
						t.Errorf("argv %q passed --effort for effort none", planned.Command())
					}
				} else {
					assertFlagValue(t, planned.Command(), "--effort", string(effort))
				}
				for _, kv := range planned.Env() {
					if strings.HasPrefix(kv, "CLAUDE_CODE_EXTRA_BODY=") || kv == "CLAUDE_CODE_EXTRA_BODY" {
						t.Errorf("turn env for %s/%s sets %q", model, effort, kv)
					}
				}
				if slices.Contains(planned.Inherit(), "CLAUDE_CODE_EXTRA_BODY") {
					t.Errorf("turn inherit for %s/%s includes CLAUDE_CODE_EXTRA_BODY", model, effort)
				}
			}
		}
		missingEffort := kfix7AgentJob(t, dir)
		missingEffort.Spec.Agent.Route.Model, missingEffort.Spec.Agent.Route.Effort = "sonnet", ""
		if _, err := claudecli.New().Turn(worker.Invocation{Job: missingEffort}); !errors.Is(err, worker.ErrRefused) {
			t.Errorf("empty effort error = %v, want %v", err, worker.ErrRefused)
		}
	})

	t.Run("container-turn-drops-poisoned-extra-body", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("Linux container runtime test")
		}
		dir := t.TempDir()
		rt := podman.New(podman.Settings{
			Executable: fakePodmanRecordingArgs(t, dir),
			Environ: []string{
				"PATH=" + os.Getenv("PATH"),
				`CLAUDE_CODE_EXTRA_BODY={"thinking":{"type":"disabled"}}`,
			},
			VerifyPlacement: func(context.Context, int) error { return nil },
		})
		job := kfix7AgentJob(t, dir)
		job.Spec.Agent.Route.Model, job.Spec.Agent.Route.Effort = "sonnet", contract.EffortHigh
		kfix7Write(t, string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=step10b-claude56-token\n"))
		t.Cleanup(func() {
			ctx, cancel := livewait.Detached(t)
			defer cancel()
			_ = rt.Close(ctx, job)
		})
		got, err := rt.Run(t.Context(), worker.Invocation{Job: job, Runner: claudecli.New(), Stdin: []byte("Prompt.\n")})
		kfix7Must(t, err)
		if got.Result == nil || got.Failure != nil {
			t.Fatalf("container turn failed: result=%v failure=%+v", got.Result, got.Failure)
		}
		if got.ModelReported == nil || *got.ModelReported != "claude-sonnet-5-6" {
			t.Errorf("ModelReported = %v, want claude-sonnet-5-6", got.ModelReported)
		}
		for _, file := range []string{"create-args", "exec-args"} {
			raw, err := os.ReadFile(filepath.Join(dir, file))
			kfix7Must(t, err)
			if strings.Contains(string(raw), "CLAUDE_CODE_EXTRA_BODY") {
				t.Errorf("podman %s passed CLAUDE_CODE_EXTRA_BODY:\n%s", file, raw)
			}
		}
		execRaw, err := os.ReadFile(filepath.Join(dir, "exec-args"))
		kfix7Must(t, err)
		execArgs := strings.Split(strings.TrimSpace(string(execRaw)), "\n")
		assertFlagValue(t, execArgs, "--model", "sonnet")
		assertFlagValue(t, execArgs, "--effort", "high")
	})
}

func assertFlagValue(t *testing.T, argv []string, flag, want string) {
	t.Helper()
	i := slices.Index(argv, flag)
	if i < 0 || i+1 >= len(argv) || argv[i+1] != want {
		t.Errorf("argv %q missing %s %s", argv, flag, want)
	}
}

func fakePodmanRecordingArgs(t *testing.T, stateDir string) string {
	t.Helper()
	script := `#!/bin/sh
set -eu
state="$1"
shift
case "$1" in
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  rm) /bin/rm -f "$state/running" "$state/container";;
  create)
    printf '%s\n' "$@" > "$state/create-args"
    printf '%s\n' "$3" > "$state/container";;
  start)
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fake-id","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{}}}]\n' "$running";;
  container)
    [ "$2" = exists ] || exit 125
    [ -f "$state/container" ] || exit 1;;
  exec)
    [ -f "$state/running" ]
    printf '%s\n' "$@" > "$state/exec-args"
    sid=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --session-id|--resume) sid="$2"; shift 2;;
        *) shift;;
      esac
    done
    /bin/cat >/dev/null
    result=$(/bin/cat "$state/result")
    printf '{"type":"system","subtype":"init","session_id":"%s","model":"claude-sonnet-5-6","claude_code_version":"2.1.355"}\n' "$sid"
    printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$sid" "$result";;
  *) exit 125;;
esac
`
	inner := filepath.Join(stateDir, "podman-inner")
	kfix7Must(t, fakebin.Write(inner, []byte(script), 0o700))
	wrapper := filepath.Join(stateDir, "podman")
	kfix7Must(t, fakebin.Write(wrapper, []byte("#!/bin/sh\nexec '"+inner+"' '"+stateDir+"' \"$@\"\n"), 0o700))
	var compact bytes.Buffer
	kfix7Must(t, json.Compact(&compact, shipped.ResearchDone[json.RawMessage](t)))
	kfix7Write(t, filepath.Join(stateDir, "result"), compact.Bytes())
	return wrapper
}
