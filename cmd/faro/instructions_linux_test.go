//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A job prepares at its own agent_skills_commit, never the daemon's newer
// selected ref: its role's instructions and selected skills are read there,
// a role the config names only for a later commit does not stand in its way,
// and a commit the repository lacks fails the job's instructions outright,
// with no fallback to the daemon's own.
func TestInstructionsForPreparesAtTheJobsOwnCommit(t *testing.T) {
	dir := shortTempDir(t)
	skills := filepath.Join(dir, "skills")
	fixtureMust(t, os.Mkdir(skills, 0o700))
	serveGit(t, skills, "init", "-b", "main", "--object-format=sha1")
	const roleA, roleB = "Research role at the job's commit A.", "Research role at the daemon's newer commit B."
	commitA := commitFlatSkills(t, skills, roleA, "commitA")
	writeFixtureFile(t, filepath.Join(skills, "roles", "reviewer", "role.yaml"), []byte(
		"version: \"1\"\nid: reviewer\nstatus: active\ndescription: \"New role added at commit B.\"\ninstructions:\n  - instructions.md\nskills: []\n"))
	writeFixtureFile(t, filepath.Join(skills, "roles", "reviewer", "instructions.md"), []byte("Reviewer role at commit B.\n"))
	serveGit(t, skills, "branch", "selected", commitFlatSkills(t, skills, roleB, "commitB"))

	var cfg contract.Config
	cfg.Timeouts.GitS = 30
	cfg.AgentSkills = contract.ConfigAgentSkills{Path: contract.AbsPath(skills), Ref: "selected"}
	cfg.Roles = contract.ConfigRoles{
		"research": {WorkTypes: []contract.Key{"research"}},
		"reviewer": {WorkTypes: []contract.Key{"research"}},
	}
	instructions := instructionsFor(func() contract.Config { return cfg }, skills)
	jobAt := func(name, commit string) contract.Job {
		job := agentJobFixture(t, filepath.Join(dir, name))
		job.Spec.Agent.AgentSkillsCommit = contract.GitSHA(commit)
		return job
	}

	job := jobAt("own-commit", commitA)
	text, err := instructions(t.Context(), job)
	if err != nil || !strings.Contains(text, roleA) || strings.Contains(text, roleB) {
		t.Errorf("instructions at the job's commit A = (%q, %v), want commit A's role alone", text, err)
	}
	skill := readFixtureFile(t, filepath.Join(string(job.Paths.RunDir), "cli", "skills", "flat-skill", "SKILL.md"))
	if string(skill) != fixtureSkillBody("flat-skill", "commitA") {
		t.Errorf("skill installed from another commit than the job's: %q", skill)
	}

	job = jobAt("missing-commit", strings.Repeat("d", 40))
	if text, err := instructions(t.Context(), job); err == nil {
		t.Errorf("instructions at a commit the repository lacks = %q, want an error", text)
	}
	if _, err := os.Stat(filepath.Join(string(job.Paths.RunDir), "cli", "skills", "flat-skill")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a skill was installed for a job whose commit the repository lacks: %v", err)
	}
}
