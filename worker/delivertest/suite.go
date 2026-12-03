// Package delivertest is the conformance suite every adapter of the worker's
// Deliverer port passes (ADR 0030), and an in-memory adapter that passes it.
package delivertest

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// Target is a test's hold on the place an adapter delivers to.
type Target interface {
	Aim(req worker.DeliverRequest) worker.DeliverRequest // sets the target key, repo and remote
	Writes() int                                         // deliveries that landed
	Holds(ref string) bool
	Occupy(t *testing.T, req worker.DeliverRequest) // other content at req's place
	Advance(n int)                                  // the target moves before each of the next n writes
	Cut(down bool)                                  // unreachable, or reachable again
	CutAtWrite()                                    // the next write lands, then the target is unreachable
}

// Request is a fresh logical delivery of a research result aimed at target.
func Request(t *testing.T, target Target, seq int64, title string) worker.DeliverRequest {
	body := contract.DeliverSpecResultBody{"status": "done", "title": title, "summary": "A conformance note.",
		"document_md": "# " + title + "\n\nOne paragraph.\n", "findings": []any{}, "open_questions": []any{}, "question": nil,
		"sources": []any{map[string]any{"kind": "repo_path", "ref": "docs/SPEC.md", "note": "Vault delivery"}}}
	return target.Aim(worker.DeliverRequest{Scratch: t.TempDir(), Spec: contract.DeliverSpec{
		SourceStageRunID: "0193a1b2-c3d4-7e5f-8a9b-000000000002", DeliveryDir: contract.AbsPath(t.TempDir()),
		Result:  contract.DeliverSpecResult{Schema: contract.OutputContract("faro/result.research.v2"), RoutingKey: contract.StageOutcomeDone, Body: body},
		TaskSeq: contract.Seq(seq), Title: title, Created: "2026-12-02T02:08:15.949110333Z"}})
}

// Run checks one adapter; newPair returns a fresh adapter and its target per case.
func Run(t *testing.T, newPair func(t *testing.T) (worker.Deliverer, Target)) {
	t.Run("a fresh delivery lands once", func(t *testing.T) {
		d, target := newPair(t)
		got := Delivered(t, d, Request(t, target, 1, "Fresh delivery"), false)
		check(t, target.Holds(*got.Ref) && target.Writes() == 1, "%s is not held after one write (%d)", *got.Ref, target.Writes())
	})
	t.Run("a replay of one delivery dir writes nothing", func(t *testing.T) {
		d, target := newPair(t)
		req := Request(t, target, 2, "Replayed delivery")
		first := Delivered(t, d, req, false)
		same(t, Delivered(t, d, req, true), first, target, 1)
	})
	t.Run("a replay after other deliveries landed is recovered", func(t *testing.T) { // G-3
		d, target := newPair(t)
		req := Request(t, target, 3, "Earlier delivery")
		first := Delivered(t, d, req, false)
		Delivered(t, d, Request(t, target, 4, "Later delivery"), false)
		same(t, Delivered(t, d, req, true), first, target, 2)
	})
	t.Run("an occupied place is rejected and written nothing", func(t *testing.T) { // G-3d
		d, target := newPair(t)
		req := Request(t, target, 5, "Occupied delivery")
		target.Occupy(t, req)
		before := target.Writes()
		rejected(t, d, req, contract.DeliveryRejectionPathExists)
		check(t, target.Writes() == before, "a rejected delivery wrote")
	})
	t.Run("one race is absorbed and four are not", func(t *testing.T) { // G-3e
		d, target := newPair(t)
		target.Advance(1)
		Delivered(t, d, Request(t, target, 6, "Raced once"), false)
		target.Advance(4)
		rejected(t, d, Request(t, target, 7, "Raced four times"), contract.DeliveryRejectionPushRaced)
		check(t, target.Writes() == 1, "%d writes, want 1", target.Writes())
	})
	t.Run("an unreachable target fails before writing and the retry delivers", func(t *testing.T) {
		d, target := newPair(t)
		req := Request(t, target, 8, "Unreachable delivery")
		target.Cut(true)
		class := Deliver(t, d, req).Failure
		check(t, class == contract.FailureClassSpawnError || class == contract.FailureClassGitFetchTimeout,
			"failure %q, want a retryable spawn_error or git_fetch_timeout", class)
		check(t, target.Writes() == 0, "an unreachable target was written")
		target.Cut(false)
		Delivered(t, d, req, false)
	})
	t.Run("a target lost at the write is unreconciled and the retry probes", func(t *testing.T) { // G-1e
		d, target := newPair(t)
		req := Request(t, target, 9, "Lost reply")
		target.CutAtWrite()
		class := Deliver(t, d, req).Failure
		check(t, class == contract.FailureClassUnreconciled, "failure %q, want unreconciled", class)
		target.Cut(false)
		got := Delivered(t, d, req, true)
		check(t, target.Holds(*got.Ref) && target.Writes() == 1, "%s after %d writes, want one held write", *got.Ref, target.Writes())
	})
}

// Deliver runs one delivery: exactly one of a delivery.v1 result for the
// request's target and a failure comes back.
func Deliver(t *testing.T, d worker.Deliverer, req worker.DeliverRequest) worker.DeliverOutcome {
	t.Helper()
	out, err := d.Deliver(t.Context(), req)
	check(t, err == nil && (out.Result == nil) != (out.Failure == ""), "outcome %s, failure %q, error %v", show(out.Result), out.Failure, err)
	if out.Result != nil {
		_, err := decode.Decode("faro/delivery.v1", []byte(show(out.Result)))
		check(t, err == nil && out.Result.Target == req.Spec.Target, "result %s for target %s: %v", show(out.Result), req.Spec.Target, err)
	}
	return out
}

// Delivered runs one delivery that must land, recovered or not.
func Delivered(t *testing.T, d worker.Deliverer, req worker.DeliverRequest, recovered bool) contract.DeliveryResult {
	t.Helper()
	r := Deliver(t, d, req).Result
	check(t, r != nil && r.Status == contract.DeliveryStatusDelivered && r.Recovered == recovered && r.Ref != nil &&
		r.Commit != nil && r.Blob != nil, "got %s, want delivered with recovered %v", show(r), recovered)
	return *r
}

func rejected(t *testing.T, d worker.Deliverer, req worker.DeliverRequest, why contract.DeliveryRejection) {
	t.Helper()
	r := Deliver(t, d, req).Result
	check(t, r != nil && r.Status == contract.DeliveryStatusRejected && r.Rejection != nil && *r.Rejection == why,
		"got %s, want rejected(%s)", show(r), why)
}

func same(t *testing.T, got, first contract.DeliveryResult, target Target, writes int) {
	t.Helper()
	check(t, *got.Ref == *first.Ref && *got.Commit == *first.Commit && *got.Blob == *first.Blob,
		"replay gave %s@%s, want %s@%s", *got.Ref, *got.Commit, *first.Ref, *first.Commit)
	check(t, target.Writes() == writes, "%d writes, want %d", target.Writes(), writes)
}

func show(r *contract.DeliveryResult) string {
	raw, _ := json.Marshal(r)
	return string(raw)
}

func check(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}
