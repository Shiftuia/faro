package step6_test

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

// A queued task keeps its pinned declaration's execute role after the declaration changes. Startup never judges
// that role (roles are agent-skills'); the scheduler starts the task only when its effective role there, the pinned
// stage role or the task's own role where the pinned stage allows an override, is one agent-skills offers, and
// otherwise leaves it waiting while the other queued task takes the one slot.
func TestQueuedPinnedExecuteRole(t *testing.T) {
	for _, tt := range []struct {
		name                       string
		override, explicit, starts bool
	}{
		{"default missing", true, false, false}, {"allowed override", true, true, true}, {"ignored override", false, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t)
			d := f.decl.Decl
			d.Version++
			agent := *d.Stages[0].Agent
			agent.Role, agent.RoleOverride = "retired", tt.override
			d.Stages = slices.Clone(d.Stages)
			d.Stages[0].Agent = &agent
			ds, e := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": []byte(encoded(t, d))}))
			must(t, e)
			f.pin(t, f.db, ds[0])
			var role *contract.Key
			if tt.explicit {
				research := contract.Key("research")
				role = &research
			}
			f.task(t, f.db, 10, "queued", "execute", "p2", role, ds[0].Ref)
			f.task(t, f.db, 11, "queued", "execute", "p2", nil, f.decl.Ref)
			must(t, store.ReadTx(t.Context(), f.db, func(tx *sql.Tx) error { return store.CheckStartup(t.Context(), tx, f.cfg) }))

			eng := engine.New(f.db, f.cfg, suiteRoles(), func() time.Time { return instant(minute) }, nil)
			must(t, eng.Startup(t.Context()))
			must(t, eng.Schedule(t.Context()))
			started := id(11)
			if tt.starts {
				started = id(10)
			}
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)
			want(t, scalar[string](t, f.peer, `SELECT r.task_id FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id
 WHERE o.kind='start_job'`), started)
		})
	}
}

// A git replace object cannot change the instructions LoadRole reads at a pinned commit.
func TestGitReplacementCannotChangePinnedInstructions(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Faro", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Dir = repo
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q", "-b", "main")
	dir := filepath.Join(repo, "roles", "research")
	must(t, os.MkdirAll(dir, 0700))
	must(t, os.WriteFile(filepath.Join(dir, "role.yaml"), []byte("version: \"1\"\nid: research\nstatus: active\ndescription: role\n"+
		"instructions: [instructions.md]\nskills: []\nwork_types: [research]\npermission_ceiling: [ro]\n"), 0600))
	commit := func(s string) string {
		must(t, os.WriteFile(filepath.Join(dir, "instructions.md"), []byte(s), 0600))
		git("add", ".")
		git("commit", "-qm", "fixture")
		return git("rev-parse", "HEAD")
	}
	pin := commit("Original instructions.\n")
	cfg := example[contract.Config](t, "config.example")
	cfg.AgentSkills.Path = contract.AbsPath(repo)
	load := func() string {
		t.Helper()
		r, resolved, e := roles.LoadRole(t.Context(), cfg, pin, "research", "research")
		must(t, e)
		want(t, resolved, pin)
		return string(r.Instructions)
	}
	before := load()
	want(t, strings.TrimSpace(before), "Original instructions.")
	replacement := commit("Replacement instructions.\n")
	git("replace", pin, replacement)
	want(t, git("show", pin+":roles/research/instructions.md"), "Replacement instructions.")
	want(t, load(), before)
}
