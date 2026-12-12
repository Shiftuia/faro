package task

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A role declaring an image applies it on its one work type only: the same role bound to another work type keeps that
// type's declared image.
func TestRoleImageAppliesOnlyToItsWorkType(t *testing.T) {
	env := testEnv(t, false)
	videoRef := "localhost/faro-toolchain-video@sha256:" + strings.Repeat("d", 64)
	env.Config.Images["video"] = contract.ImageRow{Ref: videoRef}
	video := contract.Key("video")
	bridge := env.Config.Roles["dev"]
	bridge.Image = &video
	env.Config.Roles["dev"] = bridge

	role, route := contract.Key("dev"), contract.Route{AccountID: "primary-account"}
	stage, _ := env.Graph.Stage("execute")
	for _, tc := range []struct{ workType, want string }{
		{string(contract.RoleImageWorkType), videoRef},
		{"research", env.Config.Images["agent"].Ref},
	} {
		s := State{
			Task: &Task{Record: contract.TaskRecord{WorkType: contract.WorkTypeRef{Name: contract.Key(tc.workType)}}},
			Runs: []Run{{Record: contract.StageRunRecord{Role: &role, Route: &route}}},
		}
		_, _, spec, _, err := buildExecuteJob(s, 0, stage, env, &seqIDs{})
		if err != nil {
			t.Fatalf("%s: %v", tc.workType, err)
		}
		if got := spec.Agent.Image; got != tc.want {
			t.Errorf("%s: image = %q, want %q", tc.workType, got, tc.want)
		}
	}
}
