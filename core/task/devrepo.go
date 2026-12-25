package task

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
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

// buildDevToolchains copies every configured [images.<key>] row declaring caches,
// private_env, a thread_env, mounts, shm_mib or scratch, by key, with each cache directory under
// cacheRoot/<key> (run-isolation: "One module cache per toolchain").
func buildDevToolchains(images contract.ConfigImages, cacheRoot contract.AbsPath) contract.DevSpecToolchains {
	var out contract.DevSpecToolchains
	for key, row := range images {
		if len(row.Caches) == 0 && row.PrivateEnv == nil && len(row.ThreadEnv) == 0 &&
			len(row.Mounts) == 0 && row.ShmMiB == nil && row.Scratch == nil {
			continue
		}
		if out == nil {
			out = contract.DevSpecToolchains{}
		}
		facts := contract.ToolchainFacts{
			PrivateEnv: row.PrivateEnv, ThreadEnv: slices.Clone(row.ThreadEnv),
			Mounts: slices.Clone(row.Mounts), ShmMiB: row.ShmMiB, Scratch: row.Scratch,
		}
		for _, c := range row.Caches {
			facts.Caches = append(facts.Caches, contract.ToolchainFactsCachesElem{Env: c.Env, Dir: joinAbsPath(joinAbsPath(cacheRoot, key), c.Dir)})
		}
		out[key] = facts
	}
	return out
}

// countSucceededOnOutcome is the task's succeeded runs of stage whose routing_key is on, the
// bounded-edge count a run just ending adds itself to (work-types-and-roles: "Traversals
// counted"). A red check of a shared tip is no task's traversal.
func countSucceededOnOutcome(g *graph.Graph, runs []Run, stage contract.Key, on contract.StageOutcome) int {
	n := 0
	for i, r := range runs {
		rec := r.Record
		if _, shared := redSharedTip(g, runs, i); shared {
			continue
		}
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
		ev := endTask(&s, in, *exhausted.End, newestOutputRef(s.Runs), ids)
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

// diffBaseOf is the commit the task's change is measured from, for a diff_base (work-types-and-roles: "Review
// input"): the root of the chain of bases of the newest output recorded at commit, following each output's base while
// it is another recorded output's commit of the task. An output recorded on an integrate conflict's main, or a
// rebased check's on main's pin, therefore roots every later diff there, and no result of any stage is read. Starting
// at the commit the job checks out, not at the newest output, keeps an older checkout (review's implement output
// after a rebased check) measured from its own root. Nil when no output holds commit.
func diffBaseOf(runs []Run, commit contract.GitSHA) *contract.GitSHA {
	step := -1
	for i := len(runs) - 1; i >= 0 && step < 0; i-- {
		if out := runs[i].Record.Output; out != nil && out.Commit == commit {
			step = i
		}
	}
	if step < 0 {
		return nil
	}
	base := runs[step].Record.Output.Base
	// Commits are unique to their output, so every step goes to an older run and the loop ends within len(runs).
	for step > 0 {
		next := -1
		for i := 0; i < step; i++ {
			if out := runs[i].Record.Output; out != nil && out.Commit == base {
				next = i
			}
		}
		if next < 0 {
			break
		}
		base, step = runs[next].Record.Output.Base, next
	}
	return &base
}

// earlierRound is the newest succeeded run of stageDef among runs (the runs before the current one) that stored a
// result, and the commit it read: the checkout the same selection gave it, the newest input_from output before it. A
// later review round judges the delta from that commit and that run's findings (task 14505). Nil, nil for a stage's
// first round, when current (the commit this run checks out) is the commit that run read (a rerun after a decision
// gate's answer, nothing new to judge), and when that run's change was measured from another diff base than diffBase:
// an integrate conflict rebased the change onto a newer main, so a delta would carry main's own commits and the round
// reviews it whole.
func earlierRound(runs []Run, stageDef contract.WorkTypeStage, resumed bool, current, diffBase *contract.GitSHA) (*contract.StageRunRecord, *contract.GitSHA) {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if rec.Stage != stageDef.ID || rec.State != contract.StageRunStateSucceeded || rec.Result == nil ||
			rec.ResultSchema == nil || rec.RoutingKey == nil {
			continue
		}
		read := roMainOutput(runs[:i], stageDef.InputFrom, resumed)
		if read == nil {
			return nil, nil
		}
		// A rerun on the same output (a decision gate's answer) is no later round: nothing new came after it.
		if current != nil && read.Output.Commit == *current {
			return nil, nil
		}
		if before := diffBaseOf(runs, read.Output.Commit); before == nil || diffBase == nil || *before != *diffBase {
			return nil, nil
		}
		return rec, &read.Output.Commit
	}
	return nil, nil
}

// rebaseOf is the dev.rebase of an rw-main job whose input is an integrate conflict or conflict_protected: the change from the checkout's
// diff base (from) to its commit goes onto the main commit the conflict names. Nil for any other input, and without a
// checkout there is no change to move.
func rebaseOf(inputs contract.AgentSpecInputs, checkout *contract.JobReposElemCheckout, from *contract.GitSHA) *contract.DevRebase {
	in := inputs.StageResult
	// A continuation's partial already holds the rebased change.
	if in == nil || checkout == nil || from == nil || checkout.Continuation != nil ||
		in.Schema != contract.OutputContractFaroResultIntegrateV5 ||
		(in.RoutingKey != contract.StageOutcomeConflict && in.RoutingKey != contract.StageOutcomeConflictProtected) {
		return nil
	}
	main, _ := in.Body["main"].(string)
	if main == "" {
		return nil
	}
	return &contract.DevRebase{Onto: contract.GitSHA(main), From: *from}
}

// continuationOf is the checkout of an rw-main attempt that continues a stopped run's work: when the newest earlier run
// of the same stage (runs, those before the current one) failed holding a partial_output, its partial commit, with the
// stage's original base and start and the stopped run's route. Nil otherwise, so a stage's retry after any other end, or
// after a run that kept nothing, starts from the stage's input as before (run-isolation: "A stage continues from its
// partial"). Every other kind of end of the stage in between (a halt, a non-limit failure) leaves no partial on the
// newest run, so it makes the next attempt fresh. A partial that holds protected edits carries the owner's verdict on
// them (protectedVerdict), read from gates.
func continuationOf(runs []Run, gates []contract.GateRecord, stage contract.Key) *contract.JobReposElemCheckout {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if rec.Stage != stage {
			continue
		}
		p := rec.PartialOutput
		if rec.State != contract.StageRunStateFailed || p == nil || rec.Route == nil {
			return nil
		}
		k := &contract.JobReposElemCheckoutContinuation{Base: p.Base, Start: copyPtr(p.Start), CLI: rec.Route.CLI, Model: rec.Route.Model}
		if pe := p.ProtectedEdit; pe != nil {
			k.Protected = &contract.JobReposElemCheckoutContinuationProtected{
				Verdict: protectedVerdict(gates, rec.ID), Paths: slices.Clone(pe.Paths),
			}
		}
		return &contract.JobReposElemCheckout{Commit: p.Commit, FromRun: rec.ID, Continuation: k}
	}
	return nil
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

// maxTestWeakeningRuns is job.v1 inputs.test_weakening's bound on runs listed.
const maxTestWeakeningRuns = 50

// testWeakeningInput is, for a read-only job, one entry per succeeded run of a stage in inputFrom whose recorded output
// names test weakenings, oldest first and the newest maxTestWeakeningRuns: what the review must find a written reason
// for (work-types-and-roles: "Test weakening for the review"). Nil when no output names any.
func testWeakeningInput(runs []Run, inputFrom []contract.Key) []contract.RunTestWeakening {
	var out []contract.RunTestWeakening
	for _, r := range runs {
		rec := r.Record
		if rec.State != contract.StageRunStateSucceeded || rec.Output == nil || len(rec.Output.TestWeakening) == 0 ||
			!slices.Contains(inputFrom, rec.Stage) {
			continue
		}
		out = append(out, contract.RunTestWeakening{StageRunID: rec.ID, Items: slices.Clone(rec.Output.TestWeakening)})
	}
	if len(out) > maxTestWeakeningRuns {
		out = out[len(out)-maxTestWeakeningRuns:]
	}
	return out
}

// roMainOutput is the output an ro-main run checks out: the newest one of its input_from stages. A resumed task entered
// past those stages (at check, say) has none of them, so the newest output of any stage stands in: the rebasing run's
// tree, which review then judges from main's pin.
func roMainOutput(runs []Run, inputFrom []contract.Key, resumed bool) *contract.StageRunRecord {
	if src := latestOutputAmong(runs, inputFrom); src != nil || !resumed {
		return src
	}
	return newestOutputRun(runs)
}

// newestOutputRun is the newest succeeded run of the task that recorded an output, nil without one.
func newestOutputRun(runs []Run) *contract.StageRunRecord {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if rec.State == contract.StageRunStateSucceeded && rec.Output != nil && !sharedTip(*rec) {
			return rec
		}
	}
	return nil
}

// newestOutputRef is the ref@commit of the newest output any run of the task recorded, "" never: nil without one. An
// end an exhausted edge takes names it, so `faro task resume` continues from the last tree (work-types-and-roles:
// "Bounded edges"); the out ref stays until workspace retention.
func newestOutputRef(runs []Run) *string {
	rec := newestOutputRun(runs)
	if rec == nil {
		return nil
	}
	v := rec.Output.Ref + "@" + string(rec.Output.Commit)
	return &v
}
