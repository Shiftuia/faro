package worker

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// transcriptTrustRunner is a Runner that records each read of a transcript it is asked for.
type transcriptTrustRunner struct {
	Runner
	read []string
}

func (r *transcriptTrustRunner) NamesOwnSessions() bool { return false }

func (r *transcriptTrustRunner) Transcript(_ contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	r.read = append(r.read, session)
	return &ref
}

// exit.json is written on the payload's side, so collection reads the transcript it points at only
// once a valid invocation confirms the session the writer's job assigned: never for a pointer and
// confirmation replaced by another session's, an invocation that is no valid one, or no
// confirmation at all.
func TestCollectionReadsOnlyTheTranscriptOfTheAssignedConfirmedSession(t *testing.T) {
	const assigned, foreign = "0193a1b2-c3d4-7e5f-8a9b-000000000009", "0193a1b2-c3d4-7e5f-8a9b-0000000000a2"
	for _, row := range []struct {
		name    string
		n       int
		session *string
		read    bool
	}{
		{"assigned session", 1, new(assigned), true},
		{"replaced confirmation", 1, new(foreign), false},
		{"invalid invocation", 0, new(assigned), false},
		{"no confirmation", 1, nil, false},
	} {
		runner := &transcriptTrustRunner{}
		w := New(Dependencies{Runners: map[contract.CLI]Runner{contract.CLISubscription: runner}})
		job := contract.Job{Spec: contract.JobSpec{Agent: &contract.AgentSpec{
			Route:   contract.Route{CLI: contract.CLISubscription},
			Session: contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: assigned},
		}}}
		exit := &exitRecord{
			Invocations: []contract.Invocation{{N: row.n, SessionID: row.session}},
			Transcript:  &contract.TranscriptRef{Path: "/run/cli/projects/work/" + foreign + ".jsonl"},
		}
		w.refreshTranscript(job, exit)
		if row.read {
			if len(runner.read) != 1 || runner.read[0] != assigned || exit.Transcript == nil {
				t.Errorf("%s: reads %q, pointer %v; want one read of the assigned session", row.name, runner.read, exit.Transcript)
			}
			continue
		}
		if len(runner.read) != 0 || exit.Transcript != nil {
			t.Errorf("%s: reads %q, pointer %v; want no read and no pointer", row.name, runner.read, exit.Transcript)
		}
	}
}
