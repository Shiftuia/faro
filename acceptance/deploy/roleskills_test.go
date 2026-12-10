package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
)

// registry is the agent-skills skills.yaml the role-skill cases commit: one usable repo: skill, one bundled skill as
// the live registry lists humanizer, and an unselected skill of each source kind serve never installs.
const registry = "version: '1'\nskills:\n" +
	"  codebase-inspection:\n    source: repo:cli/software-development/codebase-inspection\n" +
	"    target: software-development/codebase-inspection\n" +
	"  humanizer:\n    source: bundled:randy/creative/humanizer\n    target: creative/humanizer\n" +
	"  airtable:\n    source: bundled:randy/productivity/airtable\n    target: productivity/airtable\n" +
	"  local-only:\n    source: abs:/opt/unselected\n    target: ops/local-only\n"

// selectSkills commits, on the fixture's agent-skills repo, the registry above with the codebase-inspection tree and
// role's manifest selecting skills, and pins f.cfg to that commit; the caller writes f.cfg.
func (f *fixture) selectSkills(t *testing.T, role string, skills ...string) {
	t.Helper()
	repo := filepath.Join(f.root, "skills")
	put(t, filepath.Join(repo, "skills.yaml"), registry)
	tree := filepath.Join(repo, "cli", "software-development", "codebase-inspection")
	must(t, os.MkdirAll(filepath.Join(tree, "references"), 0o700))
	put(t, filepath.Join(tree, "SKILL.md"), "---\nname: codebase-inspection\ndescription: Fixture skill\n---\nBody.\n")
	put(t, filepath.Join(tree, "references", "issues.md"), "A fixture reference.\n")
	put(t, filepath.Join(repo, "roles", role, "role.yaml"), "version: '1'\nid: "+role+
		"\nstatus: active\ndescription: Fixture role\ninstructions: [instructions.md]\nskills: ["+strings.Join(skills, ", ")+"]\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "skills")
	f.cfg["agent_skills"].(document)["ref"] = git(t, repo, "rev-parse", "HEAD")
}

// A role whose skills all install from the pinned tree validates, whatever unselected registry entries hold, and
// validate's materialisation of every role leaves nothing behind: not in the state dir, not in its TMPDIR.
func TestValidateAcceptsRolesWhoseSkillsInstallFromThePin(t *testing.T) {
	f := newFixture(t)
	f.selectSkills(t, "agent-run", "codebase-inspection")
	f.write(t, f.cfg)
	tmp := filepath.Join(f.root, "tmp")
	must(t, os.Mkdir(tmp, 0o700))
	cmd := f.command(livewait.Context(t), "config", "validate")
	for i, kv := range cmd.Env {
		if strings.HasPrefix(kv, "TMPDIR=") {
			cmd.Env[i] = "TMPDIR=" + tmp
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "ok\n" {
		t.Fatalf("validate: %v, output %q; want exit 0 and ok", err, out)
	}
	if got := f.stateEntries(t); len(got) != 0 {
		t.Errorf("validate left %q in the state dir", got)
	}
	entries, err := os.ReadDir(tmp)
	must(t, err)
	for _, e := range entries {
		t.Errorf("validate left %q in its TMPDIR", e.Name())
	}
}
