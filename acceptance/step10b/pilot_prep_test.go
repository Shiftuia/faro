package step10b_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/worker"
)

// Config loading enforces the account token_file contract: owner-only 0600
// regular file (no symlink) with one `CLAUDE_CODE_OAUTH_TOKEN=<value>` line,
// never echoing token bytes in errors, and rejecting removed credential_home
// (ADR 0028, ADR 0029).
// INV-3
func TestPilotPrepConfigTokenFileValidation(t *testing.T) {
	const leakCanary = "pilot-prep-config-canary-5b8d10e4"

	typesDir := filepath.Join(t.TempDir(), "types")
	researchBytes, err := os.ReadFile("../../config/work-types/research.json")
	kfix7Must(t, err)
	kfix7Write(t, filepath.Join(typesDir, "research.json"), researchBytes)

	writeConfig := func(t *testing.T, accounts []map[string]any) string {
		t.Helper()
		raw, err := os.ReadFile("../../contracts/examples/config.example.json")
		kfix7Must(t, err)
		var box struct {
			Instance map[string]any `json:"instance"`
		}
		kfix7Must(t, json.Unmarshal(raw, &box))
		cfg := box.Instance
		cfg["work_types_dir"] = typesDir
		cfg["routing"].(map[string]any)["accounts"] = accounts
		delete(cfg["notify"].(map[string]any), "discord")
		var out bytes.Buffer
		kfix7Must(t, toml.NewEncoder(&out).Encode(stripNullsAndInts(cfg)))
		p := filepath.Join(t.TempDir(), "config.toml")
		kfix7Write(t, p, out.Bytes())
		return p
	}

	primaryAccount := func(tokenPath string) map[string]any {
		return map[string]any{
			"id":             "primary-account",
			"cli":            "subscription",
			"token_file":     tokenPath,
			"max_concurrent": int64(3),
			"enabled":        true,
		}
	}

	t.Run("valid-with-trailing-newline", func(t *testing.T) {
		tok := filepath.Join(t.TempDir(), "primary.token")
		kfix7Write(t, tok, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
		cfg, err := config.Load(writeConfig(t, []map[string]any{primaryAccount(tok)}))
		if err != nil {
			t.Fatalf("valid 0600 token_file rejected: %v", err)
		}
		if string(cfg.Routing.Accounts[0].TokenFile) != tok {
			t.Errorf("loaded token_file = %q, want %q", cfg.Routing.Accounts[0].TokenFile, tok)
		}
	})

	t.Run("valid-without-trailing-newline", func(t *testing.T) {
		tok := filepath.Join(t.TempDir(), "primary.token")
		kfix7Write(t, tok, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary))
		if _, err := config.Load(writeConfig(t, []map[string]any{primaryAccount(tok)})); err != nil {
			t.Fatalf("valid single-line token_file without trailing newline rejected: %v", err)
		}
	})

	badCases := []struct {
		name  string
		setup func(t *testing.T, dir string) string
	}{
		{
			name: "missing",
			setup: func(_ *testing.T, dir string) string {
				return filepath.Join(dir, "does-not-exist.token")
			},
		},
		{
			name: "mode-0644",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "mode644.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				kfix7Must(t, os.Chmod(p, 0o644))
				return p
			},
		},
		{
			name: "mode-0640",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "mode640.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				kfix7Must(t, os.Chmod(p, 0o640))
				return p
			},
		},
		{
			name: "mode-0604",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "mode604.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				kfix7Must(t, os.Chmod(p, 0o604))
				return p
			},
		},
		{
			name: "mode-0700",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "mode700.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				kfix7Must(t, os.Chmod(p, 0o700))
				return p
			},
		},
		{
			name: "symlink",
			setup: func(t *testing.T, dir string) string {
				target := filepath.Join(dir, "real.token")
				kfix7Write(t, target, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				link := filepath.Join(dir, "link.token")
				kfix7Must(t, os.Symlink(target, link))
				return link
			},
		},
		{
			name: "directory",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "dir.token")
				kfix7Must(t, os.MkdirAll(p, 0o600))
				return p
			},
		},
		{
			name: "empty",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "empty.token")
				kfix7Write(t, p, nil)
				return p
			},
		},
		{
			name: "newline-only",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "nl.token")
				kfix7Write(t, p, []byte("\n"))
				return p
			},
		},
		{
			name: "two-lines-same-key",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "two.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\nCLAUDE_CODE_OAUTH_TOKEN=second\n"))
				return p
			},
		},
		{
			name: "two-lines-extra-var",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "extra.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\nEXTRA_VAR=1\n"))
				return p
			},
		},
		{
			name: "two-lines-trailing-blank",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "blank2.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n\n"))
				return p
			},
		},
		{
			name: "comment-and-token",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "comment.token")
				kfix7Write(t, p, []byte("# comment\nCLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				return p
			},
		},
		{
			name: "wrong-key",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "wrongkey.token")
				kfix7Write(t, p, []byte("ANTHROPIC_API_KEY="+leakCanary+"\n"))
				return p
			},
		},
		{
			name: "empty-value",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "emptyval.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN=\n"))
				return p
			},
		},
		{
			name: "whitespace-value",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "wsval.token")
				kfix7Write(t, p, []byte("CLAUDE_CODE_OAUTH_TOKEN=   \n"))
				return p
			},
		},
		{
			name: "bare-value",
			setup: func(t *testing.T, dir string) string {
				p := filepath.Join(dir, "bare.token")
				kfix7Write(t, p, []byte(leakCanary+"\n"))
				return p
			},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			tok := tc.setup(t, t.TempDir())
			_, err := config.Load(writeConfig(t, []map[string]any{primaryAccount(tok)}))
			if err == nil {
				t.Fatalf("config.Load accepted bad token file (%s)", tc.name)
			}
			if !strings.Contains(err.Error(), "token_file") {
				t.Errorf("error does not name token_file: %v", err)
			}
			if strings.Contains(err.Error(), leakCanary) {
				t.Errorf("config.Load error leaked token value: %v", err)
			}
		})
	}

	t.Run("legacy-credential-home-rejected", func(t *testing.T) {
		legacyDir := filepath.Join(t.TempDir(), "account")
		kfix7Must(t, os.MkdirAll(legacyDir, 0o700))
		acct := map[string]any{
			"id":              "primary-account",
			"cli":             "subscription",
			"credential_home": legacyDir,
			"max_concurrent":  int64(3),
			"enabled":         true,
		}
		if _, err := config.Load(writeConfig(t, []map[string]any{acct})); err == nil {
			t.Fatal("config.Load accepted removed credential_home field")
		}
	})

	t.Run("disabled-account-bad-token-file-rejected", func(t *testing.T) {
		dir := t.TempDir()
		goodTok := filepath.Join(dir, "good.token")
		kfix7Write(t, goodTok, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
		badTok := filepath.Join(dir, "missing-retired.token")
		accounts := []map[string]any{
			primaryAccount(goodTok),
			{
				"id":             "retired",
				"cli":            "subscription",
				"token_file":     badTok,
				"max_concurrent": int64(1),
				"enabled":        false,
			},
		}
		_, err := config.Load(writeConfig(t, accounts))
		if err == nil {
			t.Fatal("config.Load accepted disabled account with missing token_file")
		}
		if !strings.Contains(err.Error(), "token_file") {
			t.Errorf("error does not name token_file: %v", err)
		}
	})
}

// Prepare creates `<run dir>/cli` (0700) and `<run dir>/cli/skills` (0700),
// materializes role skills into `<run dir>/cli/skills/<id>`, never writes
// into a repo checkout that tracks `.claude/skills -> ../.agents/skills`,
// and records `<run dir>/cli` as `cli_home` in `manifest.json` (ADR 0029).
// INV-3
func TestPilotPrepPrepareCreatesCLIDirWithoutTouchingCheckout(t *testing.T) {
	skillsRepo, pin, prodRole := buildProdSkillsRepo(t)

	for _, zeroSkills := range []bool{false, true} {
		name := "with-role-skills"
		role := prodRole
		if zeroSkills {
			name = "with-zero-role-skills"
			role.Skills = nil
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			taskRepo := filepath.Join(root, "repo")
			remote := filepath.Join(root, "remote.git")
			kfix7Must(t, os.MkdirAll(taskRepo, 0o700))
			kfix7Git(t, taskRepo, "init", "-b", "main", "--object-format=sha1")
			kfix7Write(t, filepath.Join(taskRepo, "README.md"), []byte("hostres-shaped fixture\n"))
			kfix7Write(t, filepath.Join(taskRepo, ".agents", "skills", "repo-local", "SKILL.md"),
				[]byte("---\nname: repo-local\ndescription: Repo local skill\n---\nRepo local body.\n"))
			kfix7Must(t, os.MkdirAll(filepath.Join(taskRepo, ".claude"), 0o700))
			kfix7Must(t, os.Symlink("../.agents/skills", filepath.Join(taskRepo, ".claude", "skills")))
			kfix7Git(t, taskRepo, "add", ".")
			kfix7Git(t, taskRepo, "commit", "-qm", "repo with tracked .claude/skills symlink")
			kfix7Git(t, taskRepo, "clone", "--bare", "--no-hardlinks", ".", remote)
			kfix7Git(t, taskRepo, "remote", "add", "origin", remote)

			cmd := loadStartCommand(t, root, taskRepo, pin)
			var payload contract.CommandPayloadStartJob
			rawPayload, err := json.Marshal(cmd.Payload)
			kfix7Must(t, err)
			kfix7Must(t, json.Unmarshal(rawPayload, &payload))
			job := payload.Job

			state := newKfix7WorkerState(job)
			w := worker.New(worker.Dependencies{
				State:    state,
				Systemd:  absentSystemd{},
				Launcher: noopLauncher{},
				Checkout: worker.IndependentCheckout(10 * time.Second),
				Instructions: func(ctx context.Context, j contract.Job) (string, string, error) {
					if err := roles.InstallSkills(ctx, skillsRepo, pin, role, filepath.Join(string(j.Paths.RunDir), "cli")); err != nil {
						return "", "", err
					}
					return string(role.Instructions), "stage guidance", nil
				},
				GitTimeout:      10 * time.Second,
				GitFetchTimeout: 10 * time.Second,
				Now:             func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
				Revision:        contract.GitSHA(strings.Repeat("a", 40)),
				Executable:      "/nonexistent/faro",
			})

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := w.Handle(ctx, cmd, 1); err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}

			runDir := string(job.Paths.RunDir)
			workspace := string(job.Paths.Workspace)
			cliDir := filepath.Join(runDir, "cli")
			skillsDir := filepath.Join(cliDir, "skills")

			// Prepare must have succeeded (job.json published, not failed with spawn_error).
			if _, err := os.Stat(filepath.Join(runDir, "job.json")); err != nil {
				t.Fatalf("Prepare failed to publish job.json on symlinked .claude/skills repo: %v (ended=%+v)", err, state.ended)
			}

			// <run dir>/cli and <run dir>/cli/skills exist as real 0700 directories.
			for _, dir := range []string{cliDir, skillsDir} {
				info, err := os.Lstat(dir)
				if err != nil {
					t.Fatalf("missing %s after Prepare: %v", dir, err)
				}
				if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm() != 0o700 {
					t.Errorf("%s mode = %v, want real 0700 directory", dir, info.Mode())
				}
			}

			if !zeroSkills {
				for _, s := range prodResearchSkills {
					got, err := os.ReadFile(filepath.Join(skillsDir, s.id, "SKILL.md"))
					if err != nil || string(got) != kfix7SkillBody(s.id, "pinned") {
						t.Errorf("skill %s under %s = (%q, %v)", s.id, skillsDir, string(got), err)
					}
				}
			}

			// Checkout symlink and .agents/skills are completely untouched.
			linkTarget, err := os.Readlink(filepath.Join(workspace, ".claude", "skills"))
			if err != nil || linkTarget != "../.agents/skills" {
				t.Errorf("workspace .claude/skills symlink altered: target=%q err=%v", linkTarget, err)
			}
			entries, err := os.ReadDir(filepath.Join(workspace, ".agents", "skills"))
			kfix7Must(t, err)
			if len(entries) != 1 || entries[0].Name() != "repo-local" {
				t.Errorf("workspace .agents/skills was modified: %d entries", len(entries))
			}

			// manifest.json records <run dir>/cli as cli_home, never token_file.
			rawManifest, err := os.ReadFile(filepath.Join(runDir, "manifest.json"))
			kfix7Must(t, err)
			var manifest contract.RunManifest
			kfix7Must(t, json.Unmarshal(rawManifest, &manifest))
			if manifest.CLIHome == nil || string(*manifest.CLIHome) != cliDir {
				t.Errorf("manifest cli_home = %v, want %q", manifest.CLIHome, cliDir)
			}
		})
	}
}

// Podman runtime mounts `<run dir>/cli` rw and `<run dir>/cli/skills` ro,
// never mounts any account home or token file, passes `CLAUDE_CODE_OAUTH_TOKEN`
// only via `podman exec --env CLAUDE_CODE_OAUTH_TOKEN` from the validated
// token file (never in create args or any argv), re-validates the token file
// before launching, and collects transcripts from `<run dir>/cli` (ADR 0029).
// INV-3
func TestPilotPrepRuntimeTokenAndPerRunCLIDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux container runtime test")
	}
	const (
		canaryToken     = "pilot-prep-runtime-canary-c4e190f3"
		poisonHostToken = "pilot-prep-poison-host-token"
		transcriptBody  = "{\"type\":\"assistant\",\"text\":\"runtime-transcript\"}\n"
		image           = "localhost/faro-agent@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		instanceID      = contract.UUID("0193a5d0-0001-7000-8000-00000000fa41")
		deploymentID    = contract.UUID("0193a5d0-0001-7000-8000-00000000fa42")
	)

	makeFakePodman := func(t *testing.T, stateDir string) string {
		t.Helper()
		script := `#!/bin/sh
set -eu
state="$1"
shift
printf '%s\n' "$1" >> "$state/calls"
{
  printf 'CALL:'
  for a in "$@"; do printf ' %s' "$a"; done
  printf '\n'
} >> "$state/argv"
case "$1" in
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  rm) /bin/rm -f "$state/running" "$state/container";;
  create)
    printf '%s\n' "$@" > "$state/create-args"
    printf '%s\n' "$3" > "$state/container"
    for arg do
      case "$arg" in
        faro.run=*) printf '%s\n' "${arg#*=}" > "$state/container-run";;
      esac
    done;;
  start)
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fake-id","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{"faro.run":"%s","faro.deployment":"` + string(deploymentID) + `"}}}]\n' "$running" "$(/bin/cat "$state/container-run")";;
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
    shift 2
    sid=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --session-id|--resume) sid="$2"; shift 2;;
        *) shift;;
      esac
    done
    printf '%s' "$cfgdir" > "$state/seen-cli-dir"
    if [ "$passed_oauth" = 1 ]; then
      printf '%s' "$oauth_val" > "$state/seen-oauth"
    else
      printf '' > "$state/seen-oauth"
    fi
    /bin/cat >/dev/null
    if [ -n "$cfgdir" ] && [ -n "$workdir" ] && [ -n "$sid" ]; then
      mangled=$(printf '%s' "$workdir" | /usr/bin/tr '/.' '\055\055')
      tdir="$cfgdir/projects/$mangled"
      /bin/mkdir -p -m 700 "$tdir"
      umask 077
      printf '%s' '` + transcriptBody + `' > "$tdir/$sid.jsonl"
    fi
    result=$(/bin/cat "$state/result")
    printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$sid" "$result";;
  *) exit 125;;
esac
`
		inner := filepath.Join(stateDir, "podman-inner")
		kfix7Write(t, inner, []byte(script))
		kfix7Must(t, os.Chmod(inner, 0o700))
		wrapper := filepath.Join(stateDir, "podman")
		kfix7Write(t, wrapper, []byte("#!/bin/sh\nexec '"+inner+"' '"+stateDir+"' \"$@\"\n"))
		kfix7Must(t, os.Chmod(wrapper, 0o700))
		rawEx, err := os.ReadFile("../../contracts/examples/result.research.done.json")
		kfix7Must(t, err)
		var box struct {
			Instance json.RawMessage `json:"instance"`
		}
		kfix7Must(t, json.Unmarshal(rawEx, &box))
		var compact bytes.Buffer
		kfix7Must(t, json.Compact(&compact, box.Instance))
		kfix7Write(t, filepath.Join(stateDir, "result"), compact.Bytes())
		return wrapper
	}

	makeRuntime := func(t *testing.T, stateDir string) (*podman.Runtime, string) {
		t.Helper()
		// Keep socket path short for sun_path even under long TMPDIR.
		sockDir, err := os.MkdirTemp("", "faro-pp-")
		kfix7Must(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sock := filepath.Join(sockDir, "proxy.sock")
		ln, err := net.Listen("unix", sock)
		kfix7Must(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		return podman.New(podman.Settings{
			Executable:   makeFakePodman(t, stateDir),
			Image:        image,
			ProxySocket:  sock,
			InstanceID:   instanceID,
			DeploymentID: deploymentID,
			VerifyPlacement: func(_ context.Context, pid int) error {
				if pid != 4242 {
					return fmt.Errorf("unexpected pid %d", pid)
				}
				return nil
			},
		}), sock
	}

	t.Run("mounts-token-and-transcript", func(t *testing.T) {
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", poisonHostToken)
		dir := t.TempDir()
		rt, proxySock := makeRuntime(t, dir)
		job := kfix7AgentJob(t, dir)
		tokenFile := string(job.Spec.Agent.TokenFile)
		kfix7Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+canaryToken+"\n"))

		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = rt.Close(ctx, job)
		})

		got, err := rt.Run(t.Context(), worker.Invocation{
			Job: job, RunnerID: "claude", CredentialMode: "subscription", Stdin: []byte("Prompt.\n"),
		})
		if err != nil {
			t.Fatalf("Runtime.Run failed: %v", err)
		}
		if got.Result == nil || got.Failure != nil {
			t.Fatalf("expected successful turn result, got failure=%+v", got.Failure)
		}

		runDir := string(job.Paths.RunDir)
		cliDir := filepath.Join(runDir, "cli")
		skillsDir := filepath.Join(cliDir, "skills")
		workspace := string(job.Paths.Workspace)

		// Verify create mounts and absence of token/account-home in create args.
		createRaw, err := os.ReadFile(filepath.Join(dir, "create-args"))
		kfix7Must(t, err)
		createArgs := strings.Split(strings.TrimSpace(string(createRaw)), "\n")
		for _, arg := range createArgs {
			if strings.Contains(arg, canaryToken) || strings.Contains(arg, "CLAUDE_CODE_OAUTH_TOKEN") {
				t.Errorf("podman create exposed OAuth token or variable name: %q", arg)
			}
			if strings.Contains(arg, tokenFile) {
				t.Errorf("podman create referenced token_file %q: %q", tokenFile, arg)
			}
		}
		wantVols := []string{
			workspace + ":" + workspace + ":ro",
			cliDir + ":" + cliDir,
			skillsDir + ":" + skillsDir + ":ro",
			proxySock + ":" + proxySock,
		}
		for _, wantVol := range wantVols {
			if !slices.Contains(createArgs, wantVol) {
				t.Errorf("podman create missing volume %q in %q", wantVol, createArgs)
			}
		}

		// Verify exec args and delivered env.
		execRaw, err := os.ReadFile(filepath.Join(dir, "exec-args"))
		kfix7Must(t, err)
		execArgs := strings.Split(strings.TrimSpace(string(execRaw)), "\n")
		if !slices.Contains(execArgs, "CLAUDE_CONFIG_DIR="+cliDir) {
			t.Errorf("podman exec missing CLAUDE_CONFIG_DIR=%s in %q", cliDir, execArgs)
		}
		if !slices.Contains(execArgs, "CLAUDE_CODE_OAUTH_TOKEN") {
			t.Errorf("podman exec missing bare CLAUDE_CODE_OAUTH_TOKEN passthrough in %q", execArgs)
		}
		allArgv, err := os.ReadFile(filepath.Join(dir, "argv"))
		kfix7Must(t, err)
		if bytes.Contains(allArgv, []byte(canaryToken)) {
			t.Error("OAuth token value leaked into podman argv")
		}
		seenCLI, err := os.ReadFile(filepath.Join(dir, "seen-cli-dir"))
		kfix7Must(t, err)
		if string(seenCLI) != cliDir {
			t.Errorf("container CLAUDE_CONFIG_DIR = %q, want %q", string(seenCLI), cliDir)
		}
		seenOAuth, err := os.ReadFile(filepath.Join(dir, "seen-oauth"))
		kfix7Must(t, err)
		if string(seenOAuth) != canaryToken {
			t.Errorf("container CLAUDE_CODE_OAUTH_TOKEN = %q, want token from token_file", string(seenOAuth))
		}

		// Verify transcript was collected from <run dir>/cli and refreshed by TranscriptKeeper.
		mangled := strings.NewReplacer("/", "-", ".", "-").Replace(workspace)
		wantPath := filepath.Join(cliDir, "projects", mangled, job.Spec.Agent.Session.SessionID+".jsonl")
		wantSum := fmt.Sprintf("%x", sha256.Sum256([]byte(transcriptBody)))
		if got.Transcript == nil || string(got.Transcript.Path) != wantPath || string(got.Transcript.SHA256) != wantSum {
			t.Fatalf("turn transcript = %+v, want path=%s sha256=%s", got.Transcript, wantPath, wantSum)
		}
		refreshed := rt.Transcript(job, *got.Transcript, job.Spec.Agent.Session.SessionID)
		if refreshed == nil || *refreshed != *got.Transcript {
			t.Errorf("Runtime.Transcript refresh = %+v, want %+v", refreshed, got.Transcript)
		}

		// Symlink swap under <run dir>/cli is still refused at collection.
		outside := filepath.Join(dir, "outside.jsonl")
		kfix7Write(t, outside, []byte(transcriptBody))
		kfix7Must(t, os.Remove(wantPath))
		kfix7Must(t, os.Symlink(outside, wantPath))
		if swapped := rt.Transcript(job, *got.Transcript, job.Spec.Agent.Session.SessionID); swapped != nil {
			t.Errorf("Runtime.Transcript trusted symlink-swapped file: %+v", swapped)
		}
	})

	for _, tc := range []struct {
		name  string
		breakToken func(t *testing.T, dir, tokenFile string)
	}{
		{
			name: "mode-0644-at-runtime",
			breakToken: func(t *testing.T, _, tokenFile string) {
				kfix7Must(t, os.Chmod(tokenFile, 0o644))
			},
		},
		{
			name: "symlink-at-runtime",
			breakToken: func(t *testing.T, dir, tokenFile string) {
				realTok := filepath.Join(dir, "real.token")
				kfix7Write(t, realTok, []byte("CLAUDE_CODE_OAUTH_TOKEN="+canaryToken+"\n"))
				kfix7Must(t, os.Remove(tokenFile))
				kfix7Must(t, os.Symlink(realTok, tokenFile))
			},
		},
		{
			name: "two-lines-at-runtime",
			breakToken: func(t *testing.T, _, tokenFile string) {
				kfix7Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+canaryToken+"\nEXTRA=1\n"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rt, _ := makeRuntime(t, dir)
			job := kfix7AgentJob(t, dir)
			tokenFile := string(job.Spec.Agent.TokenFile)
			kfix7Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+canaryToken+"\n"))
			tc.breakToken(t, dir, tokenFile)

			_, err := rt.Run(t.Context(), worker.Invocation{
				Job: job, RunnerID: "claude", CredentialMode: "subscription", Stdin: []byte("Prompt.\n"),
			})
			if err == nil {
				t.Fatalf("Runtime.Run accepted bad token file (%s)", tc.name)
			}
			if strings.Contains(err.Error(), canaryToken) {
				t.Errorf("Runtime.Run error leaked token value: %v", err)
			}
			if rawCalls, rerr := os.ReadFile(filepath.Join(dir, "calls")); rerr == nil {
				calls := strings.Fields(string(rawCalls))
				if slices.Contains(calls, "create") || slices.Contains(calls, "exec") {
					t.Errorf("Runtime.Run invoked podman create/exec despite bad token file: calls=%v", calls)
				}
			}
		})
	}
}
