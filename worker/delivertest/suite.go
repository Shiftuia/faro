// Package delivertest is the conformance suite every adapter of the worker's
// Deliverer port passes (ADR 0030), and two in-memory adapters that pass it:
// Memory, shaped like a shared notes branch, and Branch, shaped like a
// create-only branch per task. A new Deliverer is an adapter plus a Target.
package delivertest

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Target is a test's hold on the place an adapter delivers to.
type Target interface {
	// Aim sets the target key, repo and remote, and the source result the
	// adapter carries when it delivers no research note.
	Aim(req worker.DeliverRequest) worker.DeliverRequest
	Writes() int // deliveries that landed
	Holds(ref string) bool
	// Occupy puts other content at req's place and returns the declared
	// rejection the adapter must report for it.
	Occupy(t *testing.T, req worker.DeliverRequest) contract.Key
	Cut(down bool) // unreachable, or reachable again
	CutAtWrite()   // the next write lands, then the target is unreachable
}

// Racing is a Target whose place other writers move between attempts (a
// shared branch): the adapter absorbs one race and gives up after four.
type Racing interface {
	Advance(n int)       // the target moves before each of the next n writes
	Raced() contract.Key // the declared rejection after four lost races
}

// Request is a fresh logical delivery of a research result aimed at target.
func Request(t *testing.T, target Target, seq int64, title string) worker.DeliverRequest {
	body := contract.DeliverSpecResultBody{"status": "done", "title": title, "summary": "A conformance note.",
		"document_md": "# " + title + "\n\nOne paragraph.\n", "findings": []any{}, "open_questions": []any{}, "question": nil,
		"sources": []any{map[string]any{"kind": "repo_path", "ref": "docs/SPEC.md", "note": "Vault delivery"}}}
	return target.Aim(worker.DeliverRequest{Scratch: t.TempDir(), Spec: contract.DeliverSpec{
		SourceStageRunID: "0193a1b2-c3d4-7e5f-8a9b-000000000002", DeliveryDir: contract.AbsPath(t.TempDir()),
		Result:  contract.DeliverSpecResult{Schema: contract.OutputContract("faro/result.research.v2"), RoutingKey: contract.StageOutcomeDone, Body: body},
		TaskID:  contract.UUID(fmt.Sprintf("0193a1b2-c3d4-7e5f-8a9b-%012x", 0xabc000+seq)),
		TaskSeq: contract.Seq(seq), Title: title, Created: "2026-12-02T02:08:15.949110333Z"}})
}

// Run checks one adapter; newPair returns a fresh adapter and its target per case.
func Run(t *testing.T, newPair func(t *testing.T) (worker.Deliverer, Target)) {
	t.Run("its rejections are distinct keys and it accepts the source it delivers", func(t *testing.T) {
		d, target := newPair(t)
		declared := d.Rejections()
		for i, why := range declared {
			check(t, validKey(string(why)) && !slices.Contains(declared[:i], why), "declared rejection %q is no key or repeats", why)
		}
		req := Request(t, target, 1, "Accepted source")
		check(t, d.CheckStage(contract.StageDeliverParams{}, []contract.OutputContract{req.Spec.Result.Schema}) == nil,
			"CheckStage refused the source %s it delivers", req.Spec.Result.Schema)
	})
	t.Run("a fresh delivery lands once", func(t *testing.T) {
		d, target := newPair(t)
		got := Delivered(t, d, Request(t, target, 1, "Fresh delivery"), false)
		check(t, target.Holds(got.Ref) && target.Writes() == 1, "%s is not held after one write (%d)", got.Ref, target.Writes())
	})
	t.Run("a replay of one delivery dir writes nothing", func(t *testing.T) { // G-3b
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
	t.Run("an occupied place is a declared rejection and nothing is written", func(t *testing.T) { // G-3d
		d, target := newPair(t)
		req := Request(t, target, 5, "Occupied delivery")
		why := target.Occupy(t, req)
		before := target.Writes()
		Rejected(t, d, req, why)
		check(t, target.Writes() == before, "a rejected delivery wrote")
	})
	t.Run("one race is absorbed and four are not", func(t *testing.T) { // G-3e
		d, target := newPair(t)
		racing, ok := target.(Racing)
		if !ok {
			t.Skip("nothing else writes to this target's places")
		}
		racing.Advance(1)
		Delivered(t, d, Request(t, target, 6, "Raced once"), false)
		racing.Advance(4)
		Rejected(t, d, Request(t, target, 7, "Raced four times"), racing.Raced())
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
		check(t, target.Holds(got.Ref) && target.Writes() == 1, "%s after %d writes, want one held write", got.Ref, target.Writes())
	})
}

// Deliver runs one delivery: exactly one of delivered, a rejection the
// adapter declares, and a failure comes back, each storable as delivery.v2.
func Deliver(t *testing.T, d worker.Deliverer, req worker.DeliverRequest) worker.DeliverOutcome {
	t.Helper()
	out, err := d.Deliver(t.Context(), req)
	set := 0
	for _, ok := range []bool{out.Delivered != nil, out.Rejected != nil, out.Failure != ""} {
		if ok {
			set++
		}
	}
	check(t, err == nil && set == 1, "outcome %s, error %v: want exactly one of delivered, rejected and failed", show(out), err)
	switch {
	case out.Delivered != nil:
		r := out.Delivered
		check(t, r.Ref != "" && utf8.ValidString(r.Ref) && utf8.RuneCountInString(r.Ref) <= 471 && gitSHA(string(r.Commit)),
			"delivered %s: want a ref of 1..471 characters and a 40-hex commit", show(out))
	case out.Rejected != nil:
		check(t, slices.Contains(d.Rejections(), out.Rejected.Reason), "rejected for %q, which the adapter does not declare (%v)",
			out.Rejected.Reason, d.Rejections())
	}
	return out
}

// Delivered runs one delivery that must land, recovered or not.
func Delivered(t *testing.T, d worker.Deliverer, req worker.DeliverRequest, recovered bool) worker.Delivered {
	t.Helper()
	out := Deliver(t, d, req)
	check(t, out.Delivered != nil && out.Delivered.Recovered == recovered, "got %s, want delivered with recovered %v", show(out), recovered)
	return *out.Delivered
}

// Rejected runs one delivery that must be refused for why.
func Rejected(t *testing.T, d worker.Deliverer, req worker.DeliverRequest, why contract.Key) worker.Rejected {
	t.Helper()
	out := Deliver(t, d, req)
	check(t, out.Rejected != nil && out.Rejected.Reason == why, "got %s, want rejected(%s)", show(out), why)
	return *out.Rejected
}

func same(t *testing.T, got, first worker.Delivered, target Target, writes int) {
	t.Helper()
	check(t, got.Ref == first.Ref && got.Commit == first.Commit, "replay gave %s@%s, want %s@%s", got.Ref, got.Commit, first.Ref, first.Commit)
	check(t, target.Writes() == writes, "%d writes, want %d", target.Writes(), writes)
}

func show(out worker.DeliverOutcome) string {
	raw, err := json.Marshal(out)
	if err != nil {
		return fmt.Sprintf("%+v (detail is no JSON: %v)", out, err)
	}
	return string(raw)
}

// validKey is the common.v1 key rule: 1..64 bytes, no ASCII whitespace or control byte.
func validKey(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func gitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

func check(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}
