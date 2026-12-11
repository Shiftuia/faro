package step10_test

// A repo's ignore rules never fail its harvest, and a harvest that fails for any reason but a refusal says why on
// its run's end (seen 2026-12-07 on #1516: every harvest of a repo ignoring .faro-owner ended protocol_error with no
// detail).

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// A repo whose .gitignore lists Prepare's owner marker harvests as any other: the run succeeds and its commit
// holds the agent's work alone.
func TestRwRunInARepoIgnoringTheOwnerMarkerRecordsItsTree(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devRepo(t, map[string]string{
			"faro-contract.toml": devContract(devTable("build", `["docs/"]`, "1024")),
			".gitignore":         ".faro-owner\n",
			"src/main.go":        "package main\n",
		}, nil)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096})
		succeededOnce(t, out.detail)
		o := out.detail.StageRuns[0].Output
		if o == nil {
			t.Fatal("the succeeded run recorded no output")
		}
		equal(t, "out ref", refIn(t, repo.Path, outRefOf(out.published.StageRunID)), string(o.Commit))
		equal(t, "changed paths", changedPaths(t, repo.Path, string(o.Base), string(o.Commit)), "notes/change.txt")
	})
}

// A harvest that fails without refusing the tree ends its run protocol_error with its reason: one validator error
// whose keyword names the harvest step that failed, and a signature of that reason, so two different failures
// never read as the same one.
func TestRwHarvestFailureRecordsItsReason(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		run  func(repo contract.ConfigReposElem) devRun
		// keyword is the reason the run's end names.
		keyword string
	}{
		{name: "no scanner", keyword: "scanner", run: func(repo contract.ConfigReposElem) devRun {
			return devRun{repo: repo, memMiB: 4096, noScanner: true}
		}},
		// An out ref that already exists is never moved, so the harvest's last git call, which creates it, fails.
		{name: "an out ref that already exists", keyword: "update-ref", run: func(repo contract.ConfigReposElem) devRun {
			return devRun{repo: repo, memMiB: 4096,
				beforeExec: func(t *testing.T, job contract.Job, _ worker.Dependencies) {
					git(t, string(repo.Path), "update-ref", outRefOf(job.StageRunID), git(t, string(repo.Path), "rev-parse", "HEAD"))
				},
			}
		}},
	}
	// The cases run in parallel: each records its signature under mu.
	var mu sync.Mutex
	signatures := map[contract.SHA256]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				repo := devFixtureRepo(t)
				gitPath := lookGit(t)
				f := preparedRun(t)
				withGit(t, f, gitPath)
				ends := &endRecorder{}
				run := tc.run(repo)
				run.state = func(s worker.State) worker.State { ends.State = s; return ends }
				out := runDev(t, f, run)
				runs := out.detail.StageRuns
				if len(runs) == 0 || runs[0].State != contract.StageRunStateFailed ||
					optional(runs[0].FailureClass) != string(contract.FailureClassProtocolError) {
					t.Fatalf("runs %q, want the first failed(protocol_error)", ended(runs))
				}
				failure := ends.failureOf(t, runs[0].ID)
				if failure.Class != contract.FailureClassProtocolError {
					t.Fatalf("the run's end reported class %s, want protocol_error", failure.Class)
				}
				want := []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: "", Keyword: tc.keyword}}
				if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0] != want[0] {
					t.Errorf("the run's end reported validator errors %+v, want %+v", failure.ValidatorErrors, want)
				}
				mu.Lock()
				other, seen := signatures[failure.Signature]
				signatures[failure.Signature] = tc.name
				mu.Unlock()
				if seen {
					t.Errorf("failure signature %s is also %q's", failure.Signature, other)
				}
			})
		})
	}
}

// endRecorder is the writer, keeping every stage_run.ended report the worker submits.
type endRecorder struct {
	worker.State
	ends []contract.EventRecord
}

func (s *endRecorder) Submit(ctx context.Context, report contract.EventRecord) error {
	s.keep(report)
	return s.State.Submit(ctx, report)
}

func (s *endRecorder) SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error {
	s.keep(ended)
	return s.State.SubmitCompletion(ctx, started, ended)
}

func (s *endRecorder) keep(report contract.EventRecord) {
	if report.Kind == contract.EventKindStageRunEnded {
		s.ends = append(s.ends, report)
	}
}

// failureOf is the failure the worker reported on run's end.
func (s *endRecorder) failureOf(t *testing.T, run contract.UUID) contract.EventPayloadStageRunEndedFailure {
	t.Helper()
	for _, report := range s.ends {
		if report.StageRunID == nil || *report.StageRunID != run {
			continue
		}
		raw, err := json.Marshal(report.Payload["failure"])
		must(t, err)
		var failure *contract.EventPayloadStageRunEndedFailure
		must(t, json.Unmarshal(raw, &failure))
		if failure == nil {
			t.Fatalf("run %s ended with no failure", run)
		}
		return *failure
	}
	t.Fatalf("the worker reported no end of run %s among %d ends", run, len(s.ends))
	return contract.EventPayloadStageRunEndedFailure{}
}
