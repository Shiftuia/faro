package task

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func terminalInvocation(n int) contract.Invocation {
	sha := contract.SHA256(strings.Repeat("b", 64))
	return contract.Invocation{
		N: n, Kind: contract.InvocationKindInitial, StartedAt: "2026-11-26T10:00:05.000000000Z",
		EndedAt: ptr(contract.Timestamp("2026-11-26T10:00:09.000000000Z")), ExitCode: ptr(contract.Int64(0)), SessionID: ptr("s-1"),
		// Every column distinct and nonzero, so a row that drops one on its way to storage differs from this one.
		ModelReported: ptr(contract.Key("primary-model")), TerminalEvent: true,
		Usage: contract.Usage{InputTokens: 120, OutputTokens: 34, CacheReadTokens: 80000, CacheWriteTokens: 9000,
			ReasoningTokens: ptr(3), CostUSD: ptr(contract.Decimal("0.91"))},
		Stdout: contract.FileRef{Path: "runs/r1/inv.stdout", SHA256: sha, Bytes: 100},
		Stderr: contract.FileRef{Path: "runs/r1/inv.stderr", SHA256: sha},
	}
}

// endedAs reports the end of run in state with two distinct invocations and a transcript range, edited by edit.
func (d *applyDriver) endedAs(run contract.UUID, state contract.TerminalStageRunState, edit func(*contract.EventPayloadStageRunEnded)) Input {
	p := contract.EventPayloadStageRunEnded{State: state,
		Invocations: []contract.Invocation{terminalInvocation(1), terminalInvocation(2)},
		Transcript: &contract.TranscriptRef{Path: "/home/faro/.claude/projects/r1/session.jsonl",
			SHA256: contract.SHA256(strings.Repeat("c", 64)), Bytes: 10, OffsetStart: 1, OffsetEnd: 9}}
	switch state {
	case contract.TerminalStageRunStateSucceeded:
		p.Result = &contract.EventPayloadStageRunEndedResult{Schema: testResult, RoutingKey: contract.StageOutcomeDone, Body: researchDone()}
	case contract.TerminalStageRunStateFailed:
		p.Failure = &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassTransient,
			Signature: contract.SHA256(strings.Repeat("d", 64))}
	case contract.TerminalStageRunStateStopped:
	}
	if edit != nil {
		edit(&p)
	}
	return d.ended(run, p)
}

// A run's reported invocations and transcript range are kept whatever it ended as; metadata no column can hold (a
// repeated or non-positive invocation number, negative usage, a reversed range) fails the run as protocol_error with
// no result and no successor: a failure gate, or the cancel it was stopping for.
func TestTerminalMetadataIsPersistable(t *testing.T) {
	const succeeded, failed, stopped = contract.TerminalStageRunStateSucceeded, contract.TerminalStageRunStateFailed, contract.TerminalStageRunStateStopped
	duplicate := func(p *contract.EventPayloadStageRunEnded) { p.Invocations[1].N = 1 }
	reversed := func(p *contract.EventPayloadStageRunEnded) { p.Transcript.OffsetStart, p.Transcript.OffsetEnd = 2, 1 }
	for _, tc := range []struct {
		name  string
		state contract.TerminalStageRunState
		edit  func(*contract.EventPayloadStageRunEnded)
		kept  func([]contract.Invocation) // the rows a good report is kept as, from rows built apart from the report
		bad   bool
	}{
		{"kept on succeeded", succeeded, nil, nil, false},
		{"kept on failed", failed, nil, nil, false},
		{"kept on stopped", stopped, nil, nil, false},
		{"zero-length range", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Transcript.OffsetEnd = p.Transcript.OffsetStart }, nil, false},
		{"null metadata", succeeded, func(p *contract.EventPayloadStageRunEnded) {
			p.Transcript = nil
			inv := &p.Invocations[0]
			inv.EndedAt, inv.ExitCode, inv.SessionID, inv.Usage.ReasoningTokens, inv.Usage.CostUSD = nil, nil, nil, nil, nil
		}, func(rows []contract.Invocation) {
			rows[0].EndedAt, rows[0].ExitCode, rows[0].SessionID = nil, nil, nil
			rows[0].Usage.ReasoningTokens, rows[0].Usage.CostUSD = nil, nil
		}, false},
		// A signed zero is the one literal stored as another: the column holds "0".
		{"signed zero cost", succeeded, func(p *contract.EventPayloadStageRunEnded) {
			p.Invocations[0].Usage.CostUSD = ptr(contract.Decimal("-0"))
		},
			func(rows []contract.Invocation) { rows[0].Usage.CostUSD = ptr(contract.Decimal("0")) }, false},
		{"repeated invocation number", succeeded, duplicate, nil, true},
		{"invocation number zero", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Invocations[0].N = 0 }, nil, true},
		{"negative usage", succeeded, func(p *contract.EventPayloadStageRunEnded) { p.Invocations[0].Usage.InputTokens = -1 }, nil, true},
		{"reversed range", succeeded, reversed, nil, true},
		{"reversed range on failed", failed, reversed, nil, true},
		{"repeated invocation number on stopped", stopped, duplicate, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			if tc.state == stopped {
				d.accept(d.cancelled())
			}
			in := d.endedAs(run, tc.state, tc.edit)
			reported := in.Payload.(contract.EventPayloadStageRunEnded)
			d.accept(in)
			rec := d.run(run)
			if !tc.bad {
				rows := []contract.Invocation{terminalInvocation(1), terminalInvocation(2)}
				if tc.kept != nil {
					tc.kept(rows)
				}
				if rec.State != contract.StageRunState(tc.state) || !reflect.DeepEqual(rec.Transcript, reported.Transcript) ||
					!reflect.DeepEqual(rec.Invocations, rows) {
					t.Fatalf("run ended %s with transcript %+v and invocations %+v, want %s keeping the transcript and rows %+v",
						rec.State, rec.Transcript, rec.Invocations, tc.state, rows)
				}
				return
			}
			mustEndAsProtocolError(t, d, run, tc.state == stopped)
		})
	}
}

func mustEndAsProtocolError(t *testing.T, d *applyDriver, run contract.UUID, cancelled bool) {
	t.Helper()
	rec := d.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassProtocolError ||
		rec.Result != nil || rec.ResultSchema != nil || rec.RoutingKey != nil || d.newestRun() != run {
		t.Fatalf("run %s (class %v, result %v, newest run %s); want failed(protocol_error) with no result or successor",
			rec.State, rec.FailureClass, rec.Result != nil, d.newestRun())
	}
	task := d.state.Task.Record
	if cancelled {
		if task.State != contract.TaskStateCancelled {
			t.Fatalf("task %s, want cancelled", task.State)
		}
		return
	}
	if task.State != contract.TaskStateBlocked || len(d.state.Gates) != 1 || d.state.Gates[0].Kind != contract.GateKindFailure ||
		d.state.Gates[0].Context.FailureClass == nil || *d.state.Gates[0].Context.FailureClass != contract.FailureClassProtocolError {
		t.Fatalf("task %s with gates %+v, want blocked on a protocol_error failure gate", task.State, d.state.Gates)
	}
}

// A transcript path is absolute (the column's check); a relative one fails the run as protocol_error and is not
// kept.
func TestARelativeTranscriptPathIsAProtocolError(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	run := d.startedExecute()
	d.accept(d.endedAs(run, contract.TerminalStageRunStateSucceeded, func(p *contract.EventPayloadStageRunEnded) {
		p.Transcript.Path = "transcript.jsonl"
	}))
	mustEndAsProtocolError(t, d, run, false)
	if rec := d.run(run); rec.Transcript != nil {
		t.Fatalf("a relative transcript was kept: %+v", rec.Transcript)
	}
}

// The attempts of a stage are numbered 1, 2, ... with no gap: an aggregate missing one is refused on any input.
func TestAnAttemptSequenceGapFailsClosed(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	first := d.startedExecute()
	d.accept(d.endedFailed(first, contract.FailureClassTransient, nil))
	retry := d.newestRun()
	d.now = d.now.Add(2 * time.Hour)

	intact := *d
	intact.accept(intact.admitted(retry, &driverRoute, ""))

	d.state.Runs = d.state.Runs[1:]
	d.failClosed(d.cancelled())
}

// A retry whose immediate predecessor is gone fails closed even when an older attempt on the proposed route survives:
// attempts 1 and 4 with 2 and 3 missing refuse the admission, with nothing derived.
func TestAnInteriorAttemptGapFailsClosedOnAdmission(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	_, retry := d.failedForRetry(contract.FailureClassTransient)
	d.run(retry).Attempt = 4
	d.failClosed(d.admitted(retry, &driverRoute, ""))
}
