package step9_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// AC-4, AC-6. Collection may read the transcript only after a valid invocation
// confirms the session assigned by the writer in the job.
func TestTranscriptCollectionRequiresValidAssignedSession(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		for _, scenario := range []string{"assigned-session", "pointer-and-confirmation-replaced", "invalid-invocation"} {
			t.Run(scenario, func(t *testing.T) {
				const native = "{\"type\":\"native\"}\n"
				const foreignSession = "0193a1b2-c3d4-7e5f-8a9b-0000000000a2"
				raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
				f := fakeClaude(t, replay{stdout: raw, transcript: native})
				cmd, job := jobFixture(t, f, 1)
				assigned := job.Spec.Agent.Session.SessionID
				path := transcriptFile(f, job, assigned)
				process := bind().process
				reader, ok := process.(worker.TranscriptKeeper)
				if !ok {
					t.Fatal("runner does not implement TranscriptKeeper")
				}
				keeper := &observedTranscriptKeeper{Process: process, keeper: reader}
				units := &unitFake{}
				units.payload = func(ctx context.Context, runDir string) error {
					if err := units.worker.Exec(ctx, runDir); err != nil {
						return err
					}
					eq(t, "fake wrote the assigned transcript", string(read(t, path)), native)
					exitPath := runFile(job, "exit.json")
					exit := parseObject(t, read(t, exitPath))
					invocations := exit["invocations"].([]any)
					eq(t, "payload invocation count", len(invocations), 1)
					inv := invocations[0].(map[string]any)
					eq(t, "payload confirmed the assigned session", inv["session_id"], any(assigned))
					ref := exit["transcript"].(map[string]any)
					eq(t, "payload recorded the assigned transcript", ref["path"], any(path))
					switch scenario {
					case "pointer-and-confirmation-replaced":
						foreignPath := transcriptFile(f, job, foreignSession)
						write(t, foreignPath, []byte(native))
						inv["session_id"], ref["path"] = foreignSession, foreignPath
					case "invalid-invocation":
						inv["n"] = 0
					default:
						return nil
					}
					write(t, exitPath, encode(t, exit))
					return nil
				}
				w, state, cmd := startWorkerWithProcess(t, f, cmd, job, units, keeper)
				must(t, w.Handle(f.testContext(t), cmd, 1))
				must(t, units.err)
				eq(t, "unit starts", units.starts, 1)
				if scenario == "assigned-session" {
					checkOutcome(t, job, state.end, "")
					eq(t, "assigned transcript was read and reported", keeper.opened != nil && state.end.Transcript != nil, true)
					return
				}
				if keeper.opened != nil {
					t.Errorf("collection read %s without a valid invocation confirming the assigned session", keeper.opened.Path)
				}
				if state.end.Transcript != nil {
					t.Errorf("collection reported an untrusted transcript pointer: %s", state.end.Transcript.Path)
				}
			})
		}
	})
}

// Observe a completed read even if the worker later discards the end report.
type observedTranscriptKeeper struct {
	worker.Process
	keeper worker.TranscriptKeeper
	opened *contract.TranscriptRef
}

func (p *observedTranscriptKeeper) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	got := p.keeper.Transcript(job, ref, session)
	if got != nil {
		p.opened = got
	}
	return got
}

// AC-4, AC-6. Only a transcript of the confirmed session reached through the
// account's real transcript directories can survive collection.
func TestTranscriptCollectionChecksProvenance(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		for _, row := range []struct {
			name           string
			replaceSession string
			unconfirmed    bool
			linkComponent  func(string) string
		}{
			{name: "confirmed-contained"},
			{name: "foreign-session", replaceSession: "00000000-0000-4000-8000-0000000000a2"},
			{name: "unconfirmed-launch-hint", replaceSession: initialSession, unconfirmed: true},
			{name: "linked-transcript", linkComponent: func(path string) string { return path }},
			{name: "linked-project", linkComponent: filepath.Dir},
			{name: "linked-projects-root", linkComponent: func(path string) string { return filepath.Dir(filepath.Dir(path)) }},
		} {
			t.Run(row.name, func(t *testing.T) {
				const native = "{\"type\":\"native\"}\n"
				raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
				wantFailure := contract.FailureClass("")
				wantSession := initialSession
				if row.unconfirmed {
					raw = []byte("{\"type\":\"future_event\"}\n")
					wantFailure, wantSession = contract.FailureClassProtocolError, ""
				}
				f := fakeClaude(t, replay{stdout: raw, transcript: native})
				cmd, job := jobFixture(t, f, 1)
				path := transcriptFile(f, job, initialSession)
				units := &unitFake{}
				units.payload = func(ctx context.Context, runDir string) error {
					if err := units.worker.Exec(ctx, runDir); err != nil {
						return err
					}
					eq(t, "fake wrote the transcript", string(read(t, path)), native)
					if row.replaceSession != "" {
						other := transcriptFile(f, job, row.replaceSession)
						write(t, other, []byte(native))
						replaceTranscriptPointer(t, job, other, []byte(native))
					}
					if row.linkComponent != nil {
						component := row.linkComponent(path)
						outside := filepath.Join(f.root, "outside-transcript-root")
						must(t, os.Rename(component, outside))
						must(t, os.Symlink(outside, component))
					}
					return nil
				}
				_, state, _ := runWorker(t, f, cmd, job, units)
				checkOutcome(t, job, state.end, wantFailure)
				eq(t, "invocation evidence retained", len(state.end.Invocations), 1)
				assertSession(t, "invocation evidence", state.end.Invocations[0].SessionID, wantSession)
				got := state.end.Transcript
				if row.replaceSession != "" || row.linkComponent != nil {
					if got != nil {
						t.Errorf("collection kept an untrusted transcript pointer: %s", got.Path)
					}
					return
				}
				eq(t, "confirmed transcript retained", got != nil, true)
				eq(t, "confirmed transcript path", string(got.Path), path)
				eq(t, "confirmed transcript hash", got.SHA256, hash([]byte(native)))
			})
		}
	})
}

func replaceTranscriptPointer(t *testing.T, job contract.Job, path string, raw []byte) {
	t.Helper()
	exitPath := runFile(job, "exit.json")
	exit := parseObject(t, read(t, exitPath))
	exit["transcript"] = contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: hash(raw), Bytes: len(raw), OffsetEnd: len(raw),
	}
	write(t, exitPath, encode(t, exit))
}
