package agentrun_test

import (
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// videoRef is the digest-pinned ref of the fixture's [images.video] row.
const videoRef = "localhost/faro-toolchain-video@sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

// withVideo adds the video image row.
func withVideo(cfg *contract.Config) { cfg.Images["video"] = contract.ImageRow{Ref: videoRef} }

// designer is a read-only role bound to agent.run whose role.yaml declares image.
func designer(image contract.Key) contract.RoleBridge {
	b := skillstest.RO("agent.run")
	b.Image = &image
	return b
}

// designerRoles are agentRunRoles with designer declaring the video image.
func designerRoles() *skillstest.Roles {
	return skillstest.New(fixtureCommit, skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{"designer": designer("video")}))
}

// startJob schedules the task and returns its start job's image, permissions, workspace kind and dev block type.
func (f *fixture) startJob(task contract.UUID) (image, permissions, workspace, dev string) {
	f.t.Helper()
	must(f.t, f.e.Schedule(f.t.Context()))
	must(f.t, f.peer.QueryRowContext(f.t.Context(), `SELECT json_extract(o.payload_json,'$.job.spec.agent.image'),
		json_extract(o.payload_json,'$.job.spec.agent.permissions'), json_extract(o.payload_json,'$.job.workspace_kind'),
		COALESCE(json_type(o.payload_json,'$.job.dev'),'absent')
		FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, task).
		Scan(&image, &permissions, &workspace, &dev))
	return image, permissions, workspace, dev
}

// AC-1: a role whose role.yaml declares image = "video" runs its agent.run turn on the video image's ref, with the
// stage's isolation unchanged (ro, a dir workspace, no repo and no dev block); a role without one, the default
// agent-run or another client role, stays on the declared agent image.
func TestAgentRunInARoleWithAnImageLaunchesOnThatImage(t *testing.T) {
	f := newFixtureOn(t, "held", designerRoles(), withVideo)
	s := spec("designer")
	s["role"] = "designer"
	image, permissions, workspace, dev := f.startJob(f.created(clientAToken, s))
	want(t, "designer image", image, videoRef)
	want(t, "designer permissions", permissions, `["ro"]`)
	want(t, "designer workspace", workspace, "dir")
	want(t, "designer dev block", dev, "absent")

	// One fixture per role: the fixture's one account slot admits one run at a time.
	for _, role := range []string{"agent-run", "critic"} {
		g := newFixtureOn(t, "held", designerRoles(), withVideo)
		s := spec("plain")
		if role != "agent-run" {
			s["role"] = role
		}
		image, _, _, _ := g.startJob(g.created(clientAToken, s))
		want(t, "image of role "+role, image, g.cfg.Images["agent"].Ref)
	}
}
