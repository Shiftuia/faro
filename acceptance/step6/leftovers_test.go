package step6_test

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

func TestQueuedPinnedExecuteRole(t *testing.T) {
	for _, tt := range []struct {
		name                    string
		override, explicit, bad bool
	}{
		{"default missing", true, false, true}, {"allowed override", true, true, false}, {"ignored override", false, true, true},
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
			f.task(t, f.db, 10, "queued", "", "p2", role, ds[0].Ref)
			f.task(t, f.db, 11, "queued", "", "p2", nil, f.decl.Ref)
			err := store.ReadTx(t.Context(), f.db, func(tx *sql.Tx) error { return store.CheckStartup(t.Context(), tx, f.cfg) })
			if !tt.bad {
				must(t, err)
				return
			}
			if err == nil || !strings.Contains(err.Error(), id(10)) || strings.Contains(err.Error(), id(11)) {
				t.Fatalf("expected conflict naming only queued task %s, got %v", id(10), err)
			}
		})
	}
}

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
	git("init", "-q")
	dir := filepath.Join(repo, "roles", "research")
	must(t, os.MkdirAll(dir, 0700))
	must(t, os.WriteFile(filepath.Join(dir, "role.yaml"), []byte("version: \"1\"\nid: research\nstatus: active\ndescription: role\ninstructions: [instructions.md]\nskills: []\n"), 0600))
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
		set, e := roles.Load(t.Context(), cfg, pin)
		must(t, e)
		want(t, set.Commit, pin)
		r, e := set.For("research", "research")
		must(t, e)
		return string(r.Instructions)
	}
	before := load()
	want(t, strings.TrimSpace(before), "Original instructions.")
	replacement := commit("Replacement instructions.\n")
	git("replace", pin, replacement)
	want(t, git("show", pin+":roles/research/instructions.md"), "Replacement instructions.")
	want(t, load(), before)
}
