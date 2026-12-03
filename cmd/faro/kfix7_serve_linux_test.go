//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// A pending first-attempt start_job surviving a daemon restart must prepare its
// prompt and skills from the job's own agent_skills_commit, never the new
// daemon's startup commit, and fail Prepare when that commit is unavailable.
// INV-3
func TestKfix7PendingJobUsesJobSkillsCommit(t *testing.T) {
	t.Run("pending-job-resolves-its-own-commit", func(t *testing.T) {
		f := newServeFixture(t)
		skills := f.path("skills")
		// Use flat-target skills here so K-93 is isolated from K-91 nested targets.
		const roleTextA = "Role instructions from surviving job commit A."
		const roleTextB = "Role instructions from newer daemon startup commit B."
		commitA := commitFlatSkills(t, skills, roleTextA, "commitA")
		commitB := commitFlatSkills(t, skills, roleTextB, "commitB")
		round2Git(t, skills, "branch", "-f", "selected", commitB)

		// Seed a genuine pending first-attempt start_job at commit A
		// before starting faro serve at commit B.
		taskID := seedPendingResearchJob(t, f, commitA, nil)

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		eventually(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateSucceeded {
			t.Fatalf("pending job run failed: state=%s failure=%v\ndaemon: %s\npayload: %s",
				run.State, run.FailureClass, round2Read(t, f.path("faro.log")), readOptional(f.path("payload.log")))
		}
		if run.AgentSkillsCommit == nil || string(*run.AgentSkillsCommit) != commitA {
			t.Fatalf("run agent_skills_commit = %v, want job commit A (%s)", run.AgentSkillsCommit, commitA)
		}
		prompt := round2Read(t, f.path("model-prompt"))
		text := string(prompt)
		if !strings.Contains(text, roleTextA) || strings.Contains(text, roleTextB) {
			t.Errorf("Prepare loaded role instructions from daemon startup commit B instead of job commit A:\n%s", text)
		}
		if run.PromptSHA256 == nil || string(*run.PromptSHA256) != fmt.Sprintf("%x", sha256.Sum256(prompt)) {
			t.Error("prompt_sha256 does not match delivered prompt")
		}
		runDir := f.path("runs/runs/" + strings.ReplaceAll(string(run.ID), "-", ""))
		gotSkill := string(round2Read(t, filepath.Join(runDir, "cli", "skills", "flat-skill", "SKILL.md")))
		if gotSkill != fixtureSkillBody("flat-skill", "commitA") {
			t.Errorf("Prepare installed skill from wrong commit: %q", gotSkill)
		}
	})

	t.Run("missing-job-commit-fails-prepare", func(t *testing.T) {
		f := newServeFixture(t)
		skills := f.path("skills")
		// Daemon startup commit uses a valid flat-target skill so falling back to
		// startup commit would succeed instead of failing for an unrelated reason.
		commitB := commitFlatSkills(t, skills, "Daemon startup commit B.", "commitB")
		round2Git(t, skills, "branch", "-f", "selected", commitB)

		missingCommit := strings.Repeat("d", 40)
		taskID := seedPendingResearchJob(t, f, missingCommit, nil)

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		eventually(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateFailed || run.FailureClass == nil || *run.FailureClass != contract.FailureClassSpawnError {
			t.Fatalf("missing job agent_skills_commit must fail Prepare with spawn_error, got state=%s failure=%v", run.State, run.FailureClass)
		}
		if _, err := os.Stat(f.path("model-turns")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("model turn ran despite missing job agent_skills_commit: %v", err)
		}
		runDir := f.path("runs/" + strings.ReplaceAll(string(run.ID), "-", ""))
		if _, err := os.Stat(filepath.Join(runDir, "job.json")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Prepare published job.json despite missing job agent_skills_commit: %v", err)
		}
	})
}

// Stage instructions are the stage's own text, not one catch-all constant that
// repeats the generic preamble.
func TestKfix7StageInstructionsLookup(t *testing.T) {
	t.Run("research-v2-execute-not-duplicate-preamble", func(t *testing.T) {
		f := newServeFixture(t)
		skills := f.path("skills")
		pin := commitFlatSkills(t, skills, testRoleText, "stage-lookup")
		round2Git(t, skills, "branch", "-f", "selected", pin)

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		taskID := seedPendingResearchJob(t, f, pin, nil)
		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		eventually(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateSucceeded {
			t.Fatalf("research run failed: state=%s failure=%v\ndaemon: %s", run.State, run.FailureClass, round2Read(t, f.path("faro.log")))
		}
		text := string(round2Read(t, f.path("model-prompt")))
		roleAt := strings.Index(text, testRoleText)
		taskAt := strings.Index(text, "# Task ")
		if roleAt < 0 || taskAt <= roleAt+len(testRoleText) {
			t.Fatalf("prompt missing role or task section:\n%s", text)
		}
		stageText := strings.TrimSpace(text[roleAt+len(testRoleText) : taskAt])
		const oldDuplicateConstant = "Work strictly within the stage's granted permissions and finish with exactly one result that satisfies its output contract."
		if stageText == "" || stageText == oldDuplicateConstant {
			t.Errorf("research v2 execute stage text is missing or still the duplicate preamble constant: %q", stageText)
		}
	})

	// A work type is data (ADR 0030): a declaration version no binary has seen still runs, and its stage text is
	// the job's guidance, so nothing keyed by (work type, version, stage) can fail Prepare.
	t.Run("guidance-comes-from-the-job", func(t *testing.T) {
		f := newServeFixture(t)
		skills := f.path("skills")
		pin := commitFlatSkills(t, skills, testRoleText, "stage-lookup")
		round2Git(t, skills, "branch", "-f", "selected", pin)

		const guidance = "Fixture guidance carried only by the start job."
		taskID := seedPendingResearchJob(t, f, pin, func(job *contract.Job) {
			job.Spec.Agent.WorkType.Version = 99
			job.Spec.Agent.Guidance = guidance
		})

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		eventually(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateSucceeded {
			t.Fatalf("a job of an unseen declaration version failed: state=%s failure=%v\ndaemon: %s",
				run.State, run.FailureClass, round2Read(t, f.path("faro.log")))
		}
		text := string(round2Read(t, f.path("model-prompt")))
		roleAt := strings.Index(text, testRoleText)
		taskAt := strings.Index(text, "# Task ")
		if roleAt < 0 || taskAt <= roleAt+len(testRoleText) {
			t.Fatalf("prompt missing role or task section:\n%s", text)
		}
		if stageText := strings.TrimSpace(text[roleAt+len(testRoleText) : taskAt]); stageText != guidance {
			t.Errorf("stage text between role and task = %q, want the job's guidance %q", stageText, guidance)
		}
	})
}

func commitFlatSkills(t *testing.T, skillsDir, roleText, tag string) string {
	t.Helper()
	round2Write(t, filepath.Join(skillsDir, "roles", "research", "role.yaml"), []byte("version: \"1\"\nid: research\nstatus: active\ndescription: \"Flat skill fixture.\"\ninstructions:\n  - instructions.md\nskills:\n  - flat-skill\n"))
	round2Write(t, filepath.Join(skillsDir, "roles", "research", "instructions.md"), []byte(roleText+"\n"))
	round2Write(t, filepath.Join(skillsDir, "skills.yaml"), []byte("version: \"1\"\nskills:\n  flat-skill:\n    source: repo:vendor/flat-skill\n    target: flat-skill\n"))
	round2Write(t, filepath.Join(skillsDir, "vendor", "flat-skill", "SKILL.md"), []byte(fixtureSkillBody("flat-skill", tag)))
	round2Git(t, skillsDir, "add", ".")
	round2Git(t, skillsDir, "commit", "-qm", "flat skills "+tag)
	return round2Git(t, skillsDir, "rev-parse", "HEAD")
}

func seedPendingResearchJob(t *testing.T, f serveFixture, skillsCommit string, mutateJob func(*contract.Job)) contract.UUID {
	t.Helper()
	data := round2Read(t, f.configPath)
	cfg, types, err := config.LoadDataWithTypes(f.configPath, data)
	round2Must(t, err)
	dbFile := f.path("data/faro.db")
	db, err := store.OpenWriter(t.Context(), dbFile)
	round2Must(t, err)
	defer func() { round2Must(t, db.Close()) }()
	round2Must(t, store.MigrateUp(t.Context(), db))

	writer := engine.New(db, cfg, contract.GitSHA(skillsCommit), time.Now, nil)
	round2Must(t, writer.Startup(t.Context()))
	bodies := make([]engine.WorkTypeBody, 0, len(types))
	for _, wt := range types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: wt.Ref, JSON: wt.JSON, Schemas: wt.Schemas})
	}
	round2Must(t, writer.ApplyConfig(t.Context(), zeroRevision, bodies))

	spec := round2Example[contract.TaskSpec](t, "task-spec.research")
	spec.IdempotencyKey = "kfix7:seeded-pending-job"
	spec.Title = "Seeded pending research"
	specRaw := round2JSON(t, spec)
	submitHash := contract.SHA256(fmt.Sprintf("%x", sha256.Sum256(specRaw)))
	actor := contract.Actor{Kind: contract.ActorKindHuman, ID: "dima"}
	reply, err := writer.CreateTask(t.Context(), actor, spec, submitHash)
	round2Must(t, err)
	round2Must(t, writer.Schedule(t.Context()))

	var cmdID, payloadJSON string
	round2Must(t, db.QueryRowContext(t.Context(),
		"SELECT id, payload_json FROM outbox WHERE kind = 'start_job' AND state = 'pending' AND attempts = 0",
	).Scan(&cmdID, &payloadJSON))
	if mutateJob != nil {
		var payload contract.CommandPayloadStartJob
		round2Must(t, json.Unmarshal([]byte(payloadJSON), &payload))
		mutateJob(&payload.Job)
		updated := round2JSON(t, payload)
		_, err = db.ExecContext(t.Context(), "UPDATE outbox SET payload_json = ? WHERE id = ?", string(updated), cmdID)
		round2Must(t, err)
	}
	return reply.TaskID
}

func waitForFirstExecuteRun(t *testing.T, client *http.Client, taskID contract.UUID) contract.StageRunRecord {
	t.Helper()
	var run contract.StageRunRecord
	eventually(t, "first execute run completion", func() bool {
		status, raw, err := round2Request(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(taskID), nil)
		if err != nil || status != http.StatusOK {
			return false
		}
		var detail contract.TaskDetail
		round2Must(t, json.Unmarshal(raw, &detail))
		for _, record := range detail.StageRuns {
			if record.Stage == "execute" && record.Attempt == 1 {
				run = record
				return run.State == contract.StageRunStateFailed ||
					(run.State == contract.StageRunStateSucceeded && run.Capacity != nil && run.Capacity.Settled)
			}
		}
		return false
	})
	return run
}
