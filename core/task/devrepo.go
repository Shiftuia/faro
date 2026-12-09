package task

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// buildDevGitRead copies config's [dev] git_read_token_file, git_read_url and
// private_module_prefixes into the start job's git_read, filled only when a credential is
// configured (run-isolation: "A read-only git credential in dev containers").
func buildDevGitRead(dev contract.ConfigDev) *contract.GitRead {
	if dev.GitReadTokenFile == nil {
		return nil
	}
	return &contract.GitRead{
		TokenFile:      *dev.GitReadTokenFile,
		URL:            dev.GitReadURL,
		PrivateModules: append([]string{}, dev.PrivateModulePrefixes...),
	}
}

// buildDevToolchains copies every configured [images.<key>] row declaring cache_env,
// private_env, a thread_env, mounts, shm_mib or scratch, by key, with its cache directory under
// cacheRoot when it declares a cache (run-isolation: "One module cache per toolchain").
func buildDevToolchains(images contract.ConfigImages, cacheRoot contract.AbsPath) contract.DevSpecToolchains {
	var out contract.DevSpecToolchains
	for key, row := range images {
		if row.CacheEnv == nil && row.PrivateEnv == nil && len(row.ThreadEnv) == 0 &&
			len(row.Mounts) == 0 && row.ShmMiB == nil && row.Scratch == nil {
			continue
		}
		if out == nil {
			out = contract.DevSpecToolchains{}
		}
		facts := contract.ToolchainFacts{
			CacheEnv: row.CacheEnv, PrivateEnv: row.PrivateEnv, ThreadEnv: slices.Clone(row.ThreadEnv),
			Mounts: slices.Clone(row.Mounts), ShmMiB: row.ShmMiB, Scratch: row.Scratch,
		}
		if row.CacheEnv != nil {
			dir := joinAbsPath(cacheRoot, key)
			facts.CacheDir = &dir
		}
		out[key] = facts
	}
	return out
}

// countSucceededOnOutcome is the task's succeeded runs of stage whose routing_key is on, the
// bounded-edge count a run just ending adds itself to (work-types-and-roles: "Traversals
// counted").
func countSucceededOnOutcome(runs []Run, stage contract.Key, on contract.StageOutcome) int {
	n := 0
	for _, r := range runs {
		rec := r.Record
		if rec.Stage == stage && rec.State == contract.StageRunStateSucceeded && rec.RoutingKey != nil && *rec.RoutingKey == on {
			n++
		}
	}
	return n
}

// followExhaustedEdge takes a bounded edge's exhausted target once its bound is passed: a failure
// gate on the run that exhausted it, or an end (work-types-and-roles: "Bounded edges";
// gates-and-owner-controls: "An exhausted edge").
func followExhaustedEdge(
	s State,
	in Input,
	inTS time.Time,
	ended contract.StageRunRecord,
	outcome contract.StageOutcome,
	maxTraversals int,
	exhausted contract.EdgeExhausted,
	res contract.EventPayloadStageRunEndedResult,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	switch {
	case exhausted.Gate != nil:
		ctx := contract.Context{Source: contract.ContextSourceEdgeBound, StageRunID: ptr(ended.ID)}
		question := edgeBoundQuestion(ended.Stage, outcome, maxTraversals)
		return openFailureGate(s, in, inTS, ended.ID, question, ctx, env, ids, closeRun)
	case exhausted.End != nil:
		deliveryRef, err := deliveryRefFromResult(s, res, env)
		if err != nil {
			return Output{}, err
		}
		from := s.Task.Record.State
		taskOutcome := &contract.Outcome{Code: *exhausted.End, DeliveryRef: deliveryRef}
		s.Task.Record.State = contract.TaskStateDone
		s.Task.Record.PendingIntent = nil
		s.Task.Record.Outcome = taskOutcome
		s.Task.Record.ClosedAt = ptr(in.Event.Ts)
		s.Task.Record.UpdatedAt = in.Event.Ts
		ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
			From: &from, To: contract.TaskStateDone, Cause: contract.StateCauseGraphEnd, Outcome: cloneOutcome(taskOutcome),
		})
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	default:
		return Output{}, errors.New("task: edge exhausted target names neither gate nor end")
	}
}

// edgeBoundQuestion names the stage, the outcome and the bound an edge's traversals passed
// (gates-and-owner-controls: "An exhausted edge").
func edgeBoundQuestion(stage contract.Key, outcome contract.StageOutcome, maxTraversals int) string {
	return string(stage) + " took its " + string(outcome) + " edge more than max_traversals " + strconv.Itoa(maxTraversals) + " times"
}

// oldestOutputBase is the commit the task's change is measured from, for a diff_base (work-types-and-roles: "Review
// input"): the base of its oldest recorded output, the commit its writable work started from. An output recorded on
// the main commit an integrate conflict named took main's changes in (the harvest records it so only then), so from
// then on the change is measured from that commit: against the old base a resolution that differs from main's text
// conflicts again on the same main commit.
func oldestOutputBase(runs []Run) *contract.GitSHA {
	var first, conflictMain, rebased *contract.GitSHA
	for _, r := range runs {
		rec := r.Record
		if isIntegrateConflict(rec) {
			// rebased stays: a later conflict only names a newer main a later output may advance it to.
			conflictMain = nil
			if main := stringField(*rec.Result, "main"); main != "" {
				conflictMain = ptr(contract.GitSHA(main))
			}
			continue
		}
		if rec.Output == nil {
			continue
		}
		if first == nil {
			first = ptr(rec.Output.Base)
		}
		if conflictMain != nil && rec.Output.Base == *conflictMain {
			rebased = conflictMain
		}
	}
	if rebased != nil {
		return rebased
	}
	return first
}

// isIntegrateConflict is a succeeded integrate run that ended conflict with its result recorded.
func isIntegrateConflict(rec contract.StageRunRecord) bool {
	return rec.State == contract.StageRunStateSucceeded && rec.ResultSchema != nil && rec.RoutingKey != nil && rec.Result != nil &&
		*rec.ResultSchema == contract.OutputContractFaroResultIntegrateV2 && *rec.RoutingKey == contract.StageOutcomeConflict
}

// buildProtectedOutputs is, per stage protectOutputsOf names, every recorded output of that
// stage's runs in the task, oldest first, so a resumed or repeated run never drops an earlier
// one's paths (work-types-and-roles: "Protected outputs").
func buildProtectedOutputs(runs []Run, protectOutputsOf []contract.Key) []contract.ProtectedOutput {
	if len(protectOutputsOf) == 0 {
		return nil
	}
	var out []contract.ProtectedOutput
	for _, stage := range protectOutputsOf {
		for _, r := range runs {
			rec := r.Record
			if rec.Stage != stage || rec.State != contract.StageRunStateSucceeded || rec.Output == nil {
				continue
			}
			out = append(out, contract.ProtectedOutput{
				Stage: stage, FromRun: rec.ID, Base: rec.Output.Base, Commit: rec.Output.Commit,
			})
		}
	}
	return out
}

// writesProtectedPathsPtr is DevSpec.WritesProtectedPaths's own "absent means false": a pointer to
// true when the stage declares writes_protected_paths, else nil (work-types-and-roles: "Who writes
// protected paths").
func writesProtectedPathsPtr(v bool) *bool {
	if !v {
		return nil
	}
	return &v
}
