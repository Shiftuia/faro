package agentrun_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// The roles the agent-skills port names at fixtureCommit and after a push: the same engine, never rebuilt or
// reloaded, reads each stage's roles and commit from the port when it prepares the stage (task 25813).
var pushedCommit = skillstest.Commit40('b')

// preparedJob is the start job of task's one run as the writer stored it.
type preparedJob struct {
	commit, image, model, source string
}

// prepared schedules and returns task's start job: the agent-skills commit it records, its image and its route's
// model and source.
func (f *fixture) prepared(task contract.UUID) preparedJob {
	f.t.Helper()
	must(f.t, f.e.Schedule(f.t.Context()))
	var j preparedJob
	must(f.t, f.peer.QueryRowContext(f.t.Context(), `SELECT json_extract(o.payload_json,'$.job.spec.agent.agent_skills_commit'),
		json_extract(o.payload_json,'$.job.spec.agent.image'), json_extract(o.payload_json,'$.job.spec.agent.route.model'),
		json_extract(o.payload_json,'$.job.spec.agent.route.source')
		FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, task).
		Scan(&j.commit, &j.image, &j.model, &j.source))
	return j
}

// startJobs is the number of start jobs stored for task.
func (f *fixture) startJobs(task contract.UUID) int {
	f.t.Helper()
	return f.count(`SELECT 1 FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, task)
}

// refused submits s under client A and returns the 422 refusal's code and message.
func (f *fixture) refused(s object) (code, message string) {
	f.t.Helper()
	reply := f.submit(clientAToken, s, http.StatusUnprocessableEntity)
	return reply["code"].(string), reply["message"].(string)
}

// withRole is the agent.run spec of key in role.
func withRole(key, role string) object {
	s := spec(key)
	s["role"] = role
	return s
}

// twoSlots lets the fixture's one account run two turns at once, so a second task is admitted beside the first.
func twoSlots(cfg *contract.Config) {
	withVideo(cfg)
	cfg.Routing.Accounts[0].MaxConcurrent = 2
}

// AC-1: a change to a role's role.yaml pushed to agent-skills is used by the next stage the running engine prepares,
// with no restart, reload or config change, and each job records the commit it was prepared at: the designer role
// gains the video image and its own default model, the next job runs on both at the pushed commit, and the job
// prepared before the push keeps its commit, image and routing-table route.
func TestAPushedRoleChangeIsUsedByTheNextStageWithoutARestart(t *testing.T) {
	f := newFixtureOn(t, "held", skillstest.New(fixtureCommit,
		skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{"designer": agentRole()})), twoSlots)
	before := f.created(clientAToken, withRole("before", "designer"))
	first := f.prepared(before)
	want(t, "commit of the job prepared before the push", first.commit, fixtureCommit)
	want(t, "image before the push", first.image, f.cfg.Images["agent"].Ref)
	want(t, "route source before the push", first.source, string(contract.RouteSourceRoutingTable))

	changed := designer("video")
	changed.DefaultModel = &contract.Candidate{CLI: "subscription", Model: "designer-model", Effort: "low"}
	f.roles.Push(pushedCommit, skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{"designer": changed}))

	after := f.created(clientAToken, withRole("after", "designer"))
	next := f.prepared(after)
	want(t, "commit of the job prepared after the push", next.commit, pushedCommit)
	want(t, "image after the push", next.image, videoRef)
	want(t, "route model after the push", next.model, "designer-model")
	want(t, "route source after the push", next.source, string(contract.RouteSourceRoleDefault))

	again := f.prepared(before)
	if again != first {
		t.Errorf("the job prepared before the push became %+v, want %+v", again, first)
	}
	want(t, "start jobs of the first task", f.startJobs(before), 1)
}

// AC-1: a role that exists only in agent-skills, never bridged by faro's config (rw_allowed lists it, as an rw
// ceiling needs), is refused at intake before it is pushed and taken after, with no config change; a stage's
// declared role that the pushed commit lacks is refused at intake as unknown.
func TestANewReadOnlyRoleNeedsNoConfigChange(t *testing.T) {
	f := newFixtureOn(t, "held", skillstest.New(fixtureCommit, agentRunRoles()), twoSlots)
	code, _ := f.refused(withRole("early", "illustrator"))
	want(t, "refusal of a role agent-skills lacks", code, "unknown_role")

	f.roles.Push(pushedCommit, skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{"illustrator": agentRole()}))
	task := f.created(clientAToken, withRole("late", "illustrator"))
	want(t, "commit of the new role's job", f.prepared(task).commit, pushedCommit)
	if len(f.e.Config().Roles.RwAllowed) != len(f.cfg.Roles.RwAllowed) {
		t.Errorf("config roles became %+v; a pushed role needs no config change", f.e.Config().Roles)
	}

	without := agentRunRoles()
	delete(without, "agent-run")
	f.roles.Push(skillstest.Commit40('c'), without)
	code, _ = f.refused(spec("declared"))
	want(t, "refusal of agent.run when its declared role is gone", code, "unknown_role")
}

// AC-1: rw stays the owner's: a role whose role.yaml holds rw in its ceiling is refused at intake naming
// rw_allowed unless config's roles.rw_allowed lists it, and a role naming an image config has no row is refused
// naming the image.
func TestARoleAskingForRwOutsideRwAllowedIsRefused(t *testing.T) {
	roles := func() *skillstest.Roles {
		return skillstest.New(fixtureCommit, skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{
			"writer": agentRole(), "ghostly": designer("ghost"),
		}))
	}
	f := newFixtureOn(t, "held", roles(), twoSlots)
	code, message := f.refused(withRole("rw", "writer"))
	if code != "role_incompatible" || !strings.Contains(message, "rw_allowed") || !strings.Contains(message, "writer") {
		t.Errorf("an rw role outside rw_allowed: %s %q, want role_incompatible naming writer and rw_allowed", code, message)
	}
	code, message = f.refused(withRole("image", "ghostly"))
	if code != "role_incompatible" || !strings.Contains(message, "ghost") {
		t.Errorf("a role naming no image row: %s %q, want role_incompatible naming ghost", code, message)
	}

	g := newFixtureOn(t, "held", roles(), func(cfg *contract.Config) {
		twoSlots(cfg)
		cfg.Roles.RwAllowed = append(cfg.Roles.RwAllowed, "writer")
	})
	task := g.created(clientAToken, withRole("allowed", "writer"))
	want(t, "commit of the allowed rw role's job", g.prepared(task).commit, fixtureCommit)
}

// AC-1: a role removed from agent-skills while its task waits never stops the scheduler: the next pass prepares
// the other task at the pushed commit and starts nothing in the removed role.
func TestARoleRemovedFromMainLeavesOtherWorkScheduling(t *testing.T) {
	f := newFixtureOn(t, "held", skillstest.New(fixtureCommit, agentRunRoles()), twoSlots)
	orphan := f.created(clientAToken, withRole("orphan", "critic"))
	other := f.created(clientAToken, spec("other"))
	without := agentRunRoles()
	delete(without, "critic")
	f.roles.Push(pushedCommit, without)

	want(t, "commit of the other task's job", f.prepared(other).commit, pushedCommit)
	must(t, f.e.Schedule(t.Context()))
	want(t, "start jobs in the removed role", f.startJobs(orphan), 0)
}
