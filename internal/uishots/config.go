package uishots

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// configTOML is a broker-none configuration: faro serve then answers reads and intake only (no unit is ever
// started), so the seeded running run is never recovered or ended. Every path is under @DIR@.
const configTOML = `config_version = 1
work_types_dir = "@DIR@/types"
broker = "none"
clients = []

[server]
data_dir = "@DIR@/data"
state_dir = "@DIR@/state"
run_root = "@DIR@/run"
workspace_root = "@DIR@/work"
temp_root = "@DIR@/tmp"
unix_socket = "@DIR@/api/faro.sock"
lock_file = "@DIR@/state/lock"

[limits]
agent_slots = 2
aging_s = 3600
stall_s = 900
exit_grace_s = 30
stop_grace_s = 60
resume_min_s = 60
wall_budget_s = {S = 3600, M = 7200, L = 14400}

[timeouts]
git_s = 30
git_fetch_s = 30
http_s = 5
systemd_s = 10
sqlite_busy_ms = 1000

[retry]
transient_backoff_s = [60, 300]
resume_attempts = 2

[[repos]]
id = "faro"
path = "@DIR@/repo"
remote = "@DIR@/remote"
main_branch = "main"

[harvest]
gitleaks = "/usr/local/bin/gitleaks"

[git]
author = {name = "fixture", email = "fixture@example.invalid"}
credential_helper = "/bin/true"

[agent_skills]
path = "@DIR@/skills"
ref = "main"

[capacity.agent]
cpu_tokens = 1
mem_mib = 3072

[capacity.agent-build]
cpu_tokens = 4
mem_mib = 8192

[capacity.check]
cpu_tokens = 4
mem_mib = 8192

[capacity.light]
cpu_tokens = 1
mem_mib = 512

[images.agent]
ref = "localhost/faro-agent@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

[roles.test-author]
permission_ceiling = ["rw"]
work_types = ["dev.repo"]
default_model = {cli = "subscription", model = "opus", effort = "high"}

[roles.dev]
permission_ceiling = ["rw"]
work_types = ["dev.repo"]
default_model = {cli = "subscription", model = "sonnet", effort = "high"}

[roles.reviewer]
permission_ceiling = ["ro"]
work_types = ["dev.repo"]
default_model = {cli = "subscription", model = "opus", effort = "high"}

[roles.architect]
permission_ceiling = ["ro"]
work_types = ["dev.repo"]
default_model = {cli = "subscription", model = "opus", effort = "high"}

[[routing.accounts]]
id = "alpha"
cli = "subscription"
token_file = "@DIR@/state/alpha.token"
max_concurrent = 2
enabled = true

[[routing.accounts]]
id = "beta"
cli = "subscription"
token_file = "@DIR@/state/beta.token"
max_concurrent = 1
enabled = true

[[routing.table]]
work_type = "*"
stage = "*"
tier = "*"
candidates = [{cli = "subscription", model = "sonnet", effort = "medium"}]

[notify]
per_kind_min_interval_s = 60

[gates.allowed_actors]
decision = ["owner"]
failure = ["owner"]

[gates.deadline_s]
decision = 300

[maintenance]
gc_every_s = 600
backup_every_s = 3600
backup_dir = "@DIR@/backup"
backup_keep = 2
run_dir_retention_days = 2
workspace_retention_days = 2
cli_log_retention_days = 30

[observability]
log_level = "info"
engine_lag_alert_ms = 5000
outbox_stuck_alert_s = 600
disk_min_free_mib = 16
`

// roleManifest and roleInstructions are the smallest agent-skills tree roles.Load accepts for a role.
const (
	roleManifest = "version: \"1\"\nid: %s\nstatus: active\ndescription: \"Fixture role.\"\ninstructions:\n  - instructions.md\nskills: []\n"
	roleText     = "Fixture instructions.\n"
)

// writeTree writes the configuration, the token files, the work-type declarations and the agent-skills
// repository the configuration names, all under dir.
func writeTree(ctx context.Context, dir, shipped string) error {
	for _, sub := range []string{"api", "data", "state", "types/schemas", "backup", "repo", "skills"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	files := map[string]string{
		"config.toml":       strings.ReplaceAll(configTOML, "@DIR@", dir),
		"state/alpha.token": "TOKEN=fixture-alpha\n",
		"state/beta.token":  "TOKEN=fixture-beta\n",
	}
	for _, role := range []string{"test-author", "dev", "reviewer", "architect"} {
		files["skills/roles/"+role+"/role.yaml"] = fmt.Sprintf(roleManifest, role)
		files["skills/roles/"+role+"/instructions.md"] = roleText
	}
	if err := copyDeclarations(shipped, filepath.Join(dir, "types")); err != nil {
		return err
	}
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	return commitSkills(ctx, filepath.Join(dir, "skills"))
}

// copyDeclarations copies the shipped dev.repo declaration and the result schemas it names.
func copyDeclarations(shipped, dest string) error {
	for _, name := range []string{"dev.repo.json", "schemas/result.tests.v3.json", "schemas/result.implement.v6.json", "schemas/result.design.v1.json", "schemas/result.review.v3.json"} {
		raw, err := os.ReadFile(filepath.Join(shipped, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, name), raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// commitSkills makes the agent-skills directory a git repository with one commit, which is what roles.Load
// reads the role manifests from. Git is confined the way every git-creating test confines it.
func commitSkills(ctx context.Context, dir string) error {
	steps := [][]string{
		{"init", "-q", "-b", "main", "--object-format=sha1"},
		{"add", "."},
		{"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
			"commit", "-q", "-m", "fixture roles"},
	}
	for _, args := range steps {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("uishots: git %s: %w\n%s", args[0], err, out)
		}
	}
	return nil
}

// skillsCommit is the commit the agent-skills repository's main points at.
func skillsCommit(ctx context.Context, dir string) (contract.GitSHA, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("uishots: git rev-parse: %w", err)
	}
	return contract.GitSHA(strings.TrimSpace(string(out))), nil
}
