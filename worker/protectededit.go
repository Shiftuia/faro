package worker

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// protectedEditOf is faro's faro/result.protected-edit.v1 for the protected edits the harvest left out of res's tree
// (task 20166): res the agent's own result, kept verbatim as the result member, the edits' paths and their diff the
// evidence, cut to the schema's bound. Its routing key is the outcome the rule of res's outcome returns. It reports
// false when the result does not decode as the schema (a path or a count outside its bounds), so the harvest refuses
// the edits instead.
func protectedEditOf(job contract.Job, res *contract.EventPayloadStageRunEndedResult, out *harvest.Output) (*contract.EventPayloadStageRunEndedResult, bool) {
	to := job.Spec.Agent.Outcomes[string(res.RoutingKey)].ProtectedEdit
	if to == nil {
		return nil, false
	}
	paths, diff, truncated := protectedEvidence(out.ProtectedEdits)
	converted := *res
	converted.Schema, converted.RoutingKey = contract.OutputContractFaroResultProtectedEditV1, *to
	converted.Body = contract.EventPayloadStageRunEndedResultBody{
		"status": string(*to), "outcome": string(res.RoutingKey), "result": map[string]any(res.Body),
		"paths": paths, "diff": diff, "truncated": truncated,
	}
	return &converted, len(schemaViolations(job, converted)) == 0
}

// maxProtectedDiffRunes is faro/result.protected-edit.v1's bound on its diff, and common.v1 partial_output's.
const (
	maxProtectedDiffRunes   = 16384
	maxProtectedReasonRunes = 4000
	maxProtectedPaths       = 1000
	maxRelPathRunes         = 1024
)

// protectedEvidence is edits as the members of a protected-edit result and a partial's protected_edit: the paths, the
// diff as agent text cut to its bound, and whether it was cut. The one owner of how the evidence is sanitised and
// capped.
func protectedEvidence(edits *harvest.ProtectedEdits) (paths []any, diff string, truncated bool) {
	diff, truncated = cutRunes(plain(edits.Diff), maxProtectedDiffRunes)
	paths = make([]any, len(edits.Paths))
	for i, p := range edits.Paths {
		paths[i] = p
	}
	return paths, diff, truncated
}

// cutRunes is s cut to n runes, and whether it was cut.
func cutRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	return string([]rune(s)[:n]), true
}

// protectedPartialEdit is the partial_output.protected_edit of a run that ended with edits: the evidence and the run's
// own reason, its result's summary. It reports false when the evidence does not fit the schema (no path, over its
// count, or a path that is no relative local one), so the harvest refuses the edits instead.
func protectedPartialEdit(edits *harvest.ProtectedEdits, summary string) (*contract.PartialOutputProtectedEdit, bool) {
	if len(edits.Paths) == 0 || len(edits.Paths) > maxProtectedPaths {
		return nil, false
	}
	paths := make([]contract.RelPath, len(edits.Paths))
	for i, p := range edits.Paths {
		if n := utf8.RuneCountInString(p); n < 1 || n > maxRelPathRunes || !filepath.IsLocal(p) {
			return nil, false
		}
		paths[i] = contract.RelPath(p)
	}
	_, diff, truncated := protectedEvidence(edits)
	reason, _ := cutRunes(plain(summary), maxProtectedReasonRunes)
	return &contract.PartialOutputProtectedEdit{Paths: paths, Diff: diff, Truncated: truncated, Reason: reason}, true
}

// plain is s as agent text (X-7): each invalid UTF-8 sequence and each control rune but tab and newline replaced by
// U+FFFD, since a diff may hold any bytes.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && !slices.Contains([]rune{'\t', '\n'}, r)) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
}

// settleProtected executes the owner's verdict on the protected edits of the partial a continuation checks out (task
// 70469; core's continuationOf decided it, this only does it), and returns the commit to check out and the run's
// start. The commit it builds is held on the run's start ref.
//
// approve: the start becomes the stage's start (else base) with the edits as the partial has them, so the harvest no
// longer sees them as the run's change, and the partial itself is checked out. reject: the start stays, and the
// checkout is the partial with the edited paths put back as the start (else base) has them.
func (w *Worker) settleProtected(
	ctx context.Context, job contract.Job, repo contract.JobReposElem, k *contract.JobReposElemCheckoutContinuation,
) (contract.GitSHA, *contract.GitSHA, error) {
	partial, from := repo.Checkout.Commit, k.Base
	if k.Start != nil {
		from = *k.Start
	}
	req := harvest.OverlayRequest{
		Clone: string(repo.ClonePath), Scratch: filepath.Join(string(job.Paths.RunDir), "overlay"),
		Onto: from, From: partial, Paths: k.Protected.Paths, GitTimeout: w.deps.GitTimeout,
	}
	approved := k.Protected.Verdict == contract.JobReposElemCheckoutContinuationProtectedVerdictApprove
	parent, message := k.Base, "Approved protected edits"
	if !approved {
		req.Onto, req.From, parent, message = partial, from, partial, "Reverted protected edits"
	}
	tree, err := harvest.Overlay(ctx, req)
	if err != nil {
		return "", nil, err
	}
	message = fmt.Sprintf("%s of run %s\n\nFaro-Task: %s\nFaro-Run: %s\n", message, repo.Checkout.FromRun, job.TaskID, job.StageRunID)
	commit, err := w.holdCommit(ctx, job, repo, string(tree), parent, startRefOf(job.StageRunID), message)
	if err != nil {
		return "", nil, err
	}
	if approved {
		return partial, &commit, nil
	}
	return commit, k.Start, nil
}
