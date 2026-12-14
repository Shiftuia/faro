package step5_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
)

// sourceFixture is a remote agent-skills repository whose main an author moves, faro's own clone of it, and the
// agent-skills port over that clone on a fake clock (task 25813).
type sourceFixture struct {
	remote, clone string
	cfg           contract.Config
	now           time.Time
	src           *roles.Source
}

// critic is a read-only research role with its own default model.
const critic = `version: "1"
id: critic
status: active
description: Critic role
instructions: [instructions.md]
skills: []
work_types: [research]
permission_ceiling: [ro]
default_model: {cli: subscription, model: sonnet, effort: high}
`

func newSourceFixture(t *testing.T) *sourceFixture {
	t.Helper()
	remote, _ := skillsRepo(t)
	f := &sourceFixture{remote: remote, clone: filepath.Join(t.TempDir(), "skills"),
		now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	git(t, filepath.Dir(f.clone), "clone", "--quiet", remote, f.clone)
	cfg, err := load(t, toml(t, f.clone))
	check(t, err)
	f.cfg = cfg
	f.src = roles.NewSource(func() contract.Config { return f.cfg }, func() time.Time { return f.now })
	return f
}

// push commits files onto the remote's main, as an author's push does, and returns the commit.
func (f *sourceFixture) push(t *testing.T, files map[string]string) string {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(f.remote, name)
		check(t, os.MkdirAll(filepath.Dir(path), 0o700))
		writeFile(t, path, body)
	}
	return commitRoles(t, f.remote)
}

// current asks the port after d has passed since the fixture's start.
func (f *sourceFixture) current(t *testing.T, d time.Duration) (string, map[string]contract.RoleBridge) {
	t.Helper()
	f.now = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC).Add(d)
	commit, bridges, err := f.src.Current(t.Context())
	check(t, err)
	return string(commit), bridges
}

func (f *sourceFixture) remoteMain(t *testing.T) string { return git(t, f.remote, "rev-parse", "main") }

// AC-1: the port fetches faro's clone before it resolves main, at most once a minute: a role pushed before the
// first ask is there with its role.yaml bridge, a change pushed after it is not seen within the minute and is seen
// once the minute is up, with no restart and no config change.
func TestAPushToMainIsUsedOnceAMinuteHasPassed(t *testing.T) {
	f := newSourceFixture(t)
	added := f.push(t, map[string]string{"roles/critic/role.yaml": critic, "roles/critic/instructions.md": "Doubt.\n"})
	commit, bridges := f.current(t, 0)
	equal(t, commit, added)
	b, ok := bridges["critic"]
	if !ok || b.DefaultModel == nil || b.DefaultModel.Model != "sonnet" || len(b.WorkTypes) != 1 ||
		b.WorkTypes[0] != "research" || len(b.PermissionCeiling) != 1 || b.PermissionCeiling[0] != contract.PermissionRo {
		t.Fatalf("critic's bridge at the pushed commit = %+v (present %t)", b, ok)
	}
	if r, ok := bridges["research"]; !ok || r.DefaultModel == nil || r.DefaultModel.Model != "opus" {
		t.Fatalf("research's bridge = %+v (present %t)", r, ok)
	}

	changed := f.push(t, map[string]string{"roles/critic/role.yaml": critic + "image: video\n"})
	commit, bridges = f.current(t, 30*time.Second)
	equal(t, commit, added)
	if bridges["critic"].Image != nil {
		t.Errorf("a push within the minute was fetched: critic's image %q", *bridges["critic"].Image)
	}
	commit, bridges = f.current(t, 61*time.Second)
	equal(t, commit, changed)
	if img := bridges["critic"].Image; img == nil || *img != "video" {
		t.Errorf("critic's image once the minute was up = %v, want video", img)
	}
}

// AC-1: a fetch that fails never fails the ask: the port keeps the last fetched commit and its roles, and takes
// the remote's main again once a later fetch succeeds.
func TestAFailedFetchKeepsTheLastFetchedCommit(t *testing.T) {
	f := newSourceFixture(t)
	first := f.remoteMain(t)
	commit, _ := f.current(t, 0)
	equal(t, commit, first)

	pushed := f.push(t, map[string]string{"roles/critic/role.yaml": critic, "roles/critic/instructions.md": "Doubt.\n"})
	away := f.remote + ".away"
	check(t, os.Rename(f.remote, away))
	commit, bridges := f.current(t, 61*time.Second)
	equal(t, commit, first)
	if _, ok := bridges["research"]; !ok {
		t.Errorf("roles at the last fetched commit = %v, want research", bridges)
	}
	if _, ok := bridges["critic"]; ok {
		t.Error("a role from a commit never fetched is named")
	}

	check(t, os.Rename(away, f.remote))
	commit, bridges = f.current(t, 3*time.Minute)
	equal(t, commit, pushed)
	if _, ok := bridges["critic"]; !ok {
		t.Errorf("roles once a fetch succeeds = %v, want critic", bridges)
	}
}

// AC-1: a role.yaml on main that breaks a rule takes only that role away: the other roles at the same commit stay
// named.
func TestABrokenRoleOnMainLeavesTheOtherRolesUsable(t *testing.T) {
	f := newSourceFixture(t)
	broken := f.push(t, map[string]string{
		"roles/critic/role.yaml":       strings.Replace(critic, "work_types: [research]\n", "", 1),
		"roles/critic/instructions.md": "Doubt.\n",
	})
	commit, bridges := f.current(t, 0)
	equal(t, commit, broken)
	if _, ok := bridges["critic"]; ok {
		t.Error("a role whose role.yaml lacks work_types is named")
	}
	if _, ok := bridges["research"]; !ok {
		t.Errorf("roles beside a broken one = %v, want research", bridges)
	}
}

// AC-1: agent_skills.ref may still name a commit: the port stays there whatever main does.
func TestARefNamingACommitStaysThere(t *testing.T) {
	f := newSourceFixture(t)
	pinned := f.remoteMain(t)
	f.cfg.AgentSkills.Ref = contract.Key(pinned)
	f.push(t, map[string]string{"roles/critic/role.yaml": critic, "roles/critic/instructions.md": "Doubt.\n"})
	for _, d := range []time.Duration{0, 2 * time.Minute} {
		commit, bridges := f.current(t, d)
		equal(t, commit, pinned)
		if _, ok := bridges["critic"]; ok {
			t.Errorf("after %s a commit ref named a later role", d)
		}
	}
}
