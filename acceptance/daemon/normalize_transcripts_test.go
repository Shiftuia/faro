package daemon_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/jcs"
	"github.com/Shiftuia/faro/transcripts"
)

const schemaTranscript = "faro/transcript.v1"

// normalizedDoc mirrors contracts/transcript.v1.json so these tests stay decoupled
// from the root struct name before contractgen pins one.
type normalizedDoc struct {
	Schema      string                          `json:"schema"`
	StageRun    contract.UUID                   `json:"stage_run"`
	CLI         contract.CLI                    `json:"cli"`
	Normalizer  string                          `json:"normalizer"`
	Invocations []contract.TranscriptInvocation `json:"invocations"`
}

// normalizeOutcome runs `faro maintenance normalize-transcripts` and returns
// whether it finished ok and its result; a failed run must fail unavailable and
// still carry the result.
func normalizeOutcome(t *testing.T, f *fixture) (bool, contract.MaintenanceResultNormalizeTranscripts) {
	t.Helper()
	out, stderr, err := f.cli(t, nil, nil, "maintenance", "normalize-transcripts")
	if len(out) == 0 {
		t.Fatalf("faro maintenance normalize-transcripts printed no finished command (%v):\n%s", err, stderr)
	}
	doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
	if doc.Kind != contract.MaintenanceKindNormalizeTranscripts || doc.Finished == nil {
		t.Fatalf("faro maintenance normalize-transcripts printed:\n%s", out)
	}
	if doc.Finished.Ok {
		must(t, err)
	} else {
		requireCLIFailure(t, err, stderr, "unavailable")
	}
	var result contract.MaintenanceResult
	must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
	if result.Kind != contract.MaintenanceKindNormalizeTranscripts || result.NormalizeTranscripts == nil {
		t.Fatalf("normalize-transcripts finished without its result:\n%s", out)
	}
	return doc.Finished.Ok, *result.NormalizeTranscripts
}

type normRunSeed struct {
	id, created  string
	attempt      int
	endedDaysAgo int
	cli, model   string
	stdouts      [][]byte
	transcript   []byte
	runDir       string
}

func (f *fixture) seedNormRun(t *testing.T, db *sql.DB, task contract.UUID, r *normRunSeed) {
	t.Helper()
	hexID := strings.ReplaceAll(r.id, "-", "")
	r.runDir = filepath.Join(f.dir, "runs", "runs", hexID)
	must(t, os.MkdirAll(r.runDir, 0o700))
	for name, body := range map[string]string{"manifest.json": "{}\n", "exit.json": "{}\n"} {
		put(t, filepath.Join(r.runDir, name), []byte(body))
	}
	ended := time.Now().UTC().AddDate(0, 0, -r.endedDaysAgo).Format("2006-01-02T15:04:05.000000000Z")
	payload := contract.EventPayloadStageRunCreated{Stage: "execute", Kind: "execute", Attempt: r.attempt}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
		VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`,
		r.created, fixtureTime, task, r.id, appliedEvent, string(jsonBytes(t, payload)))
	model := r.model
	if model == "" {
		model = "pinned-model"
	}
	execSQL(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,
		role,resolved_cli,resolved_model,resolved_effort,route_source,account_id,run_dir)
		VALUES(?,?,'execute','execute',?,(SELECT seq FROM events WHERE id=?),'failed',?,?,'transient',
		'research',?,?,'high','routing_table','primary-account',?)`,
		r.id, task, r.attempt, r.created, fixtureTime, ended, r.cli, model, "runs/"+hexID)
	stderr := []byte("raw stderr\n")
	for i, stdout := range r.stdouts {
		n := i + 1
		kind := "initial"
		if n > 1 {
			kind = "repair"
		}
		prefix := filepath.Join(r.runDir, "inv-"+strconv.Itoa(n))
		put(t, prefix+".stdout", stdout)
		put(t, prefix+".stderr", stderr)
		execSQL(t, db, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,input_tokens,
			output_tokens,cache_read_tokens,cache_write_tokens,usage_partial,stdout_sha256,stdout_bytes,stderr_sha256,
			stderr_bytes,event_id) VALUES(?,?,?,?,?,1,0,0,0,0,0,?,?,?,?,?)`,
			r.id, n, kind, fixtureTime, ended, digest(stdout), len(stdout), digest(stderr), len(stderr), r.created)
	}
	if r.transcript != nil {
		path := filepath.Join(r.runDir, "cli", "projects", "-work", r.id+".jsonl")
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		put(t, path, r.transcript)
		execSQL(t, db, `UPDATE stage_runs SET session_id=?, transcript_path=?, transcript_sha256=?, transcript_bytes=?,
			transcript_offset_start=0, transcript_offset_end=? WHERE id=?`,
			r.id, path, digest(r.transcript), len(r.transcript), len(r.transcript), r.id)
	}
}

// checkNormalizedDoc validates raw against faro/transcript.v1, RFC 8785 canonical
// form, invocation order, ADR 0004 tagged parts, canonical tool input JSON and
// call_id pairing, and returns the decoded document.
func checkNormalizedDoc(t *testing.T, raw []byte, wantRun contract.UUID, wantCLI contract.CLI) normalizedDoc {
	t.Helper()
	if _, err := decode.Decode(schemaTranscript, raw); err != nil {
		t.Fatalf("normalized transcript fails %s: %v\n%s", schemaTranscript, err, raw)
	}
	canon, err := jcs.CanonicalJSON(raw)
	must(t, err)
	if !bytes.Equal(bytes.TrimSpace(raw), canon) {
		t.Errorf("stored normalized transcript is not RFC 8785 canonical JSON")
	}
	var doc normalizedDoc
	must(t, json.Unmarshal(raw, &doc))
	if doc.Schema != "faro.transcript.v1" || doc.StageRun != wantRun || doc.CLI != wantCLI || doc.Normalizer == "" {
		t.Fatalf("normalized header = (%q, %s, %s, %q), want (faro.transcript.v1, %s, %s, non-empty)",
			doc.Schema, doc.StageRun, doc.CLI, doc.Normalizer, wantRun, wantCLI)
	}
	for idx, inv := range doc.Invocations {
		if idx > 0 && inv.N <= doc.Invocations[idx-1].N {
			t.Errorf("invocations not ordered by n: %d followed %d", inv.N, doc.Invocations[idx-1].N)
		}
		seenCalls := map[string]bool{}
		for ti, turn := range inv.Stream.Turns {
			for mi, msg := range turn.Messages {
				for pi, part := range msg.Parts {
					nonNull := 0
					if part.Text != nil {
						nonNull++
					}
					if part.ToolCall != nil {
						nonNull++
						seenCalls[part.ToolCall.ID] = true
						inCanon, err := jcs.CanonicalJSON([]byte(part.ToolCall.InputJSON))
						if err != nil || string(inCanon) != part.ToolCall.InputJSON {
							t.Errorf("inv %d turn %d msg %d part %d: input_json %q is not canonical JSON: %v",
								inv.N, ti, mi, pi, part.ToolCall.InputJSON, err)
						}
					}
					if part.ToolResult != nil {
						nonNull++
						if !seenCalls[part.ToolResult.CallID] {
							t.Errorf("inv %d turn %d msg %d part %d: tool_result call_id %q has no earlier tool_call",
								inv.N, ti, mi, pi, part.ToolResult.CallID)
						}
					}
					if nonNull != 1 {
						t.Errorf("inv %d turn %d msg %d part %d: %d non-null members, want exactly 1 (ADR 0004)",
							inv.N, ti, mi, pi, nonNull)
					}
				}
			}
		}
	}
	return doc
}

func sumTurnTokens(stream contract.TranscriptStream) (in, out, cacheRead, cacheWrite int, reasoning *int) {
	for _, turn := range stream.Turns {
		if turn.Usage == nil {
			continue
		}
		in += turn.Usage.InputTokens
		out += turn.Usage.OutputTokens
		cacheRead += turn.Usage.CacheReadTokens
		cacheWrite += turn.Usage.CacheWriteTokens
		if turn.Usage.ReasoningTokens != nil {
			v := *turn.Usage.ReasoningTokens
			if reasoning != nil {
				v += *reasoning
			}
			reasoning = &v
		}
	}
	return in, out, cacheRead, cacheWrite, reasoning
}

// TestNormalizeTranscriptsAdaptersAndCounts (AC-1, AC-2, AC-3):
// `faro maintenance normalize-transcripts` normalizes ended runs for every
// registered CLI (subscription/claude, codex, agy) using real captures, stores
// canonical faro.transcript.v1 zstd objects alongside native transcripts, leaves
// unregistered CLIs native-only, skips already-current runs on repeat, and
// re-normalizes deterministically when a normalizer's version changes.
func TestNormalizeTranscriptsAdaptersAndCounts(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	execSQL(t, db, `INSERT OR IGNORE INTO ref_clis(value,origin,added_seq) VALUES('custom_cli','fixture',1)`)

	claudeOK := shipped.Read(t, "testdata/claude/tool-use-ok.stdout.jsonl")
	claudeBad := shipped.Read(t, "testdata/claude/malformed-midstream.stdout.jsonl")
	codexOK := shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")
	agyOK := shipped.Read(t, "testdata/agy/structured-ok.stdout.jsonl")

	claudeRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060601", created: "0193a1b2-0000-7000-8000-000000060611",
		attempt: 1, endedDaysAgo: 2, cli: "subscription", model: "claude-sonnet-5-5",
		stdouts: [][]byte{claudeOK, claudeBad}, transcript: transcriptBody("claude native"),
	}
	codexRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060602", created: "0193a1b2-0000-7000-8000-000000060612",
		attempt: 2, endedDaysAgo: 2, cli: "codex", model: "gpt-5",
		stdouts: [][]byte{codexOK},
	}
	agyRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060603", created: "0193a1b2-0000-7000-8000-000000060613",
		attempt: 3, endedDaysAgo: 2, cli: "agy", model: "gemini-3.1-pro-high",
		stdouts: [][]byte{agyOK},
	}
	unregRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060604", created: "0193a1b2-0000-7000-8000-000000060614",
		attempt: 4, endedDaysAgo: 2, cli: "custom_cli", model: "other-model",
		stdouts: [][]byte{[]byte("opaque custom stream\n")}, transcript: transcriptBody("custom native"),
	}
	for _, r := range []*normRunSeed{claudeRun, codexRun, agyRun, unregRun} {
		f.seedNormRun(t, db, task, r)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	nativeBefore := stageRun(t, f, claudeRun.id).Transcript

	ok, got := normalizeOutcome(t, f)
	wantFirst := contract.MaintenanceResultNormalizeTranscripts{Normalized: 3, NativeOnly: 1}
	if !ok || got != wantFirst {
		t.Fatalf("first normalize ok=%v result=%+v, want %+v", ok, got, wantFirst)
	}

	// Unregistered CLI stays native-only.
	if rec := stageRun(t, f, unregRun.id); rec.NormalizedTranscript != nil {
		t.Errorf("unregistered CLI run got normalized_transcript %+v, want nil", rec.NormalizedTranscript)
	}

	// Native transcript stays untouched next to the normalized object.
	claudeRec := stageRun(t, f, claudeRun.id)
	if claudeRec.Transcript == nil || nativeBefore == nil || *claudeRec.Transcript != *nativeBefore {
		t.Errorf("claude native transcript changed: got %+v, want %+v", claudeRec.Transcript, nativeBefore)
	}

	// Verify each registered CLI's normalized object and --json read.
	checkAdapter := func(r *normRunSeed) (normalizedDoc, contract.NormalizedTranscriptRef) {
		t.Helper()
		rec := stageRun(t, f, r.id)
		if rec.NormalizedTranscript == nil {
			t.Fatalf("run %s (%s) has nil normalized_transcript", r.id, r.cli)
		}
		ref := *rec.NormalizedTranscript
		objRaw, err := transcripts.Read(f.object(string(ref.SHA256)), ref.SHA256, ref.Bytes)
		must(t, err)
		doc := checkNormalizedDoc(t, objRaw, contract.UUID(r.id), contract.CLI(r.cli))
		cliJSON := f.cliOK(t, nil, nil, "transcript", "show", r.id, "--json")
		if !bytes.Equal(bytes.TrimSpace(cliJSON), objRaw) {
			t.Errorf("run %s: `transcript show --json` differs from stored object", r.id)
		}
		return doc, ref
	}

	claudeDoc, claudeRef := checkAdapter(claudeRun)
	if len(claudeDoc.Invocations) != 2 || claudeDoc.Invocations[0].N != 1 || claudeDoc.Invocations[1].N != 2 {
		t.Fatalf("claude invocations = %d, want 2 ordered [1, 2]", len(claudeDoc.Invocations))
	}
	if claudeDoc.Invocations[0].Stream.SkippedLines != 0 || claudeDoc.Invocations[1].Stream.SkippedLines != 1 {
		t.Errorf("claude skipped_lines = [%d, %d], want [0, 1]",
			claudeDoc.Invocations[0].Stream.SkippedLines, claudeDoc.Invocations[1].Stream.SkippedLines)
	}
	in, out, cr, cw, _ := sumTurnTokens(claudeDoc.Invocations[0].Stream)
	if in != 4 || out != 40 || cr != 19837 || cw != 19923 {
		t.Errorf("claude inv 1 tokens = (in=%d out=%d cr=%d cw=%d), want (4, 40, 19837, 19923)", in, out, cr, cw)
	}

	codexDoc, _ := checkAdapter(codexRun)
	if len(codexDoc.Invocations) != 1 || codexDoc.Invocations[0].Stream.SkippedLines != 0 {
		t.Fatalf("codex stream unexpected: %+v", codexDoc.Invocations)
	}
	in, out, cr, cw, _ = sumTurnTokens(codexDoc.Invocations[0].Stream)
	if in != 315 || out != 122 || cr != 24448 || cw != 0 {
		t.Errorf("codex tokens = (in=%d out=%d cr=%d cw=%d), want (315, 122, 24448, 0)", in, out, cr, cw)
	}
	var codexHasCall, codexHasResult, codexHasText bool
	for _, turn := range codexDoc.Invocations[0].Stream.Turns {
		for _, msg := range turn.Messages {
			for _, part := range msg.Parts {
				codexHasCall = codexHasCall || part.ToolCall != nil
				codexHasResult = codexHasResult || part.ToolResult != nil
				codexHasText = codexHasText || (part.Text != nil && strings.Contains(*part.Text, `"done"`))
			}
		}
	}
	if !codexHasCall || !codexHasResult || !codexHasText {
		t.Errorf("codex normalized parts missing expected content: call=%v result=%v text=%v",
			codexHasCall, codexHasResult, codexHasText)
	}

	agyDoc, _ := checkAdapter(agyRun)
	if len(agyDoc.Invocations) != 1 || agyDoc.Invocations[0].Stream.SkippedLines != 0 {
		t.Fatalf("agy stream unexpected: %+v", agyDoc.Invocations)
	}
	in, out, cr, cw, reason := sumTurnTokens(agyDoc.Invocations[0].Stream)
	if in != 10418 || out != 589 || cr != 8113 || cw != 0 || reason == nil || *reason != 551 {
		t.Errorf("agy tokens = (in=%d out=%d cr=%d cw=%d reasoning=%v), want (10418, 589, 8113, 0, 551)",
			in, out, cr, cw, reason)
	}

	// Second run: every normalized run is current, store unchanged.
	storeBefore := treeStates(t, f.storeDir())
	ok, got = normalizeOutcome(t, f)
	wantSecond := contract.MaintenanceResultNormalizeTranscripts{Current: 3, NativeOnly: 1}
	if !ok || got != wantSecond {
		t.Errorf("second normalize ok=%v result=%+v, want %+v", ok, got, wantSecond)
	}
	if now := treeStates(t, f.storeDir()); !maps.Equal(now, storeBefore) {
		t.Error("second normalize changed the store")
	}

	// Simulate an older normalizer version on claudeRun: only it re-normalizes,
	// deterministically producing the same digest and bytes.
	p.terminate(t)
	execSQL(t, db, `UPDATE stage_runs SET transcript_normalizer='claude-stream/0' WHERE id=?`, claudeRun.id)
	p = start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, got = normalizeOutcome(t, f)
	wantBump := contract.MaintenanceResultNormalizeTranscripts{Normalized: 1, Current: 2, NativeOnly: 1}
	if !ok || got != wantBump {
		t.Errorf("after version bump ok=%v result=%+v, want %+v", ok, got, wantBump)
	}
	if after := stageRun(t, f, claudeRun.id).NormalizedTranscript; after == nil || *after != claudeRef {
		t.Errorf("re-normalized ref = %+v, want deterministic %+v", after, claudeRef)
	}
}

// TestNormalizeTranscriptsMissingAndFailed (AC-2, AC-3): a run whose stdout is
// missing or fails its recorded digest stays NULL and counts as missing without
// stopping other runs; a store write failure counts as failed and fails the
// command unavailable with its result.
func TestNormalizeTranscriptsMissingAndFailed(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	good := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060621", created: "0193a1b2-0000-7000-8000-000000060631",
		attempt: 1, endedDaysAgo: 2, cli: "codex",
		stdouts: [][]byte{shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")},
	}
	gone := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060622", created: "0193a1b2-0000-7000-8000-000000060632",
		attempt: 2, endedDaysAgo: 2, cli: "codex",
		stdouts: [][]byte{shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")},
	}
	tampered := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060623", created: "0193a1b2-0000-7000-8000-000000060633",
		attempt: 3, endedDaysAgo: 2, cli: "codex",
		stdouts: [][]byte{shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")},
	}
	for _, r := range []*normRunSeed{good, gone, tampered} {
		f.seedNormRun(t, db, task, r)
	}
	must(t, os.Remove(filepath.Join(gone.runDir, "inv-1.stdout")))
	put(t, filepath.Join(tampered.runDir, "inv-1.stdout"), []byte("rewritten bytes\n"))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, got := normalizeOutcome(t, f)
	wantMissing := contract.MaintenanceResultNormalizeTranscripts{Normalized: 1, Missing: 2}
	if !ok || got != wantMissing {
		t.Errorf("normalize with missing/tampered stdout: ok=%v result=%+v, want %+v", ok, got, wantMissing)
	}
	if stageRun(t, f, good.id).NormalizedTranscript == nil {
		t.Error("valid run was not normalized alongside missing runs")
	}
	for _, id := range []string{gone.id, tampered.id} {
		if rec := stageRun(t, f, id).NormalizedTranscript; rec != nil {
			t.Errorf("run %s got normalized_transcript %+v, want nil", id, rec)
		}
	}
	p.terminate(t)

	// Unwritable store fails the command unavailable with its result.
	f2, db2, task2 := expiredGCSetup(t)
	blocked := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060624", created: "0193a1b2-0000-7000-8000-000000060634",
		attempt: 1, endedDaysAgo: 2, cli: "codex",
		stdouts: [][]byte{shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")},
	}
	f2.seedNormRun(t, db2, task2, blocked)
	p2 := start(t, faroBinary, f2)
	p2.awaitUnix(t, f2.socket)
	// The daemon refuses a store root it cannot create at startup, so the
	// store turns unwritable only once it is up: no temp file, no object.
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	must(t, os.Chmod(f2.storeDir(), 0o500))
	t.Cleanup(func() { _ = os.Chmod(f2.storeDir(), 0o700) })
	ok, got = normalizeOutcome(t, f2)
	if ok || got.Failed != 1 || got.Normalized != 0 {
		t.Errorf("normalize with blocked store: ok=%v result=%+v, want ok=false failed=1", ok, got)
	}
}

// TestTranscriptShowPagingJSONNativeAndRefusals (AC-3): `faro transcript show`
// pages normalized messages (50 per page, tool parts cut to 200 runes, footer
// `page N/M`), prints valid `faro.transcript.v1` with `--json`, prints native
// bytes with `--native [--inv N]`, returns not_found naming `--native` when
// unnormalized, and exits 2 on invalid flags or the deleted `stage-run transcript`.
func TestTranscriptShowPagingJSONNativeAndRefusals(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	normRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060641", created: "0193a1b2-0000-7000-8000-000000060651",
		attempt: 1, endedDaysAgo: 1, cli: "subscription",
		stdouts: [][]byte{[]byte("native inv1 stdout\n")}, transcript: transcriptBody("native transcript"),
	}
	unnormRun := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060642", created: "0193a1b2-0000-7000-8000-000000060652",
		attempt: 2, endedDaysAgo: 1, cli: "subscription",
		stdouts: [][]byte{[]byte("unnormalized stdout\n")}, transcript: transcriptBody("unnormalized native"),
	}
	f.seedNormRun(t, db, task, normRun)
	f.seedNormRun(t, db, task, unnormRun)

	// Build a 55-message normalized transcript with a >200-rune tool part so
	// paging (50/page) and 200-rune tool truncation are exercised deterministically.
	longText := strings.Repeat("a", 260) + "TAIL_MUST_BE_CUT"
	messages := make([]contract.TranscriptMessage, 0, 55)
	messages = append(messages,
		contract.TranscriptMessage{
			Role: contract.TranscriptRoleAssistant,
			Parts: []contract.TranscriptPart{{
				ToolCall: &contract.TranscriptToolCall{
					ID:        "call_1",
					Name:      "Write",
					InputJSON: fmt.Sprintf(`{"body":%q}`, longText),
				},
			}},
		},
		contract.TranscriptMessage{
			Role: contract.TranscriptRoleTool,
			Parts: []contract.TranscriptPart{{
				ToolResult: &contract.TranscriptToolResult{
					CallID: "call_1", Output: longText, IsError: false,
				},
			}},
		},
	)
	for i := 3; i <= 55; i++ {
		body := fmt.Sprintf("message number %d", i)
		messages = append(messages, contract.TranscriptMessage{
			Role:  contract.TranscriptRoleAssistant,
			Parts: []contract.TranscriptPart{{Text: &body}},
		})
	}
	docBytes, err := jcs.CanonicalJSON(jsonBytes(t, normalizedDoc{
		Schema:     "faro.transcript.v1",
		StageRun:   contract.UUID(normRun.id),
		CLI:        contract.CLISubscription,
		Normalizer: "claude-stream/1",
		Invocations: []contract.TranscriptInvocation{{
			N: 1, Kind: contract.InvocationKindInitial,
			Stdout: contract.TranscriptStdout{SHA256: contract.SHA256(digest(normRun.stdouts[0])), Bytes: len(normRun.stdouts[0])},
			Stream: contract.TranscriptStream{
				SkippedLines: 0,
				Turns:        []contract.TranscriptTurn{{Messages: messages}},
			},
		}},
	}))
	must(t, err)
	tmpFile := filepath.Join(t.TempDir(), "normalized.json")
	put(t, tmpFile, docBytes)
	docSHA := contract.SHA256(digest(docBytes))
	_, err = transcripts.New(f.storeDir()).Copy(tmpFile, docSHA, len(docBytes))
	must(t, err)
	execSQL(t, db, `UPDATE stage_runs SET normalized_sha256=?, normalized_bytes=?, transcript_normalizer=? WHERE id=?`,
		string(docSHA), len(docBytes), "claude-stream/1", normRun.id)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	// Default page 1: 50 messages, tool parts cut to 200 runes, footer "page 1/2".
	page1 := string(f.cliOK(t, nil, nil, "transcript", "show", normRun.id))
	if !strings.Contains(page1, "#1 1/1 ") || !strings.Contains(page1, "#50 1/1 ") || strings.Contains(page1, "#51 ") {
		t.Errorf("page 1 missing expected message range (#1..#50):\n%s", page1)
	}
	if !strings.Contains(page1, "page 1/2") {
		t.Errorf("page 1 missing footer 'page 1/2':\n%s", page1)
	}
	if strings.Contains(page1, "TAIL_MUST_BE_CUT") {
		t.Errorf("page 1 did not cut >200-rune tool part:\n%s", page1)
	}
	for _, line := range strings.Split(page1, "\n") {
		if (strings.HasPrefix(line, "#1 ") || strings.HasPrefix(line, "#2 ")) && utf8.RuneCountInString(line) > 260 {
			t.Errorf("tool line exceeds 200-rune part cap: %d runes: %s", utf8.RuneCountInString(line), line)
		}
	}

	// Page 2: messages 51..55 and footer "page 2/2".
	page2 := string(f.cliOK(t, nil, nil, "transcript", "show", normRun.id, "--page", "2"))
	if !strings.Contains(page2, "#51 1/1 ") || !strings.Contains(page2, "#55 1/1 ") || strings.Contains(page2, "#50 ") {
		t.Errorf("page 2 missing expected message range (#51..#55):\n%s", page2)
	}
	if !strings.Contains(page2, "page 2/2") {
		t.Errorf("page 2 missing footer 'page 2/2':\n%s", page2)
	}

	// --json prints the valid faro.transcript.v1 document.
	rawJSON := f.cliOK(t, nil, nil, "transcript", "show", normRun.id, "--json")
	checkNormalizedDoc(t, rawJSON, contract.UUID(normRun.id), contract.CLISubscription)

	// --native and --native --inv 1 match the raw bytes.
	if got := string(f.cliOK(t, nil, nil, "transcript", "show", normRun.id, "--native")); got != string(normRun.transcript) {
		t.Errorf("--native returned %d bytes, want %d", len(got), len(normRun.transcript))
	}
	if got := string(f.cliOK(t, nil, nil, "transcript", "show", normRun.id, "--native", "--inv", "1")); got != string(normRun.stdouts[0]) {
		t.Errorf("--native --inv 1 returned %q, want %q", got, normRun.stdouts[0])
	}

	// Unnormalized run fails not_found naming --native, while --native succeeds.
	out, stderr, err := f.cli(t, nil, nil, "transcript", "show", unnormRun.id)
	requireCLIFailure(t, err, stderr, "not_found")
	if !strings.Contains(stderr, "--native") || len(out) != 0 {
		t.Errorf("unnormalized show: stdout=%q stderr=%q, want empty stdout and stderr naming --native", out, stderr)
	}
	if got := string(f.cliOK(t, nil, nil, "transcript", "show", unnormRun.id, "--native")); got != string(unnormRun.transcript) {
		t.Errorf("unnormalized --native returned %d bytes, want %d", len(got), len(unnormRun.transcript))
	}

	// Usage errors exit 2 with empty stdout.
	for _, args := range [][]string{
		{"transcript"},
		{"transcript", "show"},
		{"transcript", "show", normRun.id, "--page", "0"},
		{"transcript", "show", normRun.id, "--page", "abc"},
		{"transcript", "show", normRun.id, "--json", "--native"},
		{"transcript", "show", normRun.id, "--inv", "1"},
		{"transcript", "show", normRun.id, "--page", "1", "--json"},
		{"transcript", "show", normRun.id, "--page", "1", "--native"},
		{"stage-run", "transcript", normRun.id},
	} {
		out, _, err := f.cli(t, nil, nil, args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || len(out) != 0 {
			t.Errorf("faro %v: err=%v out=%q, want usage status 2 and empty stdout", args, err, out)
		}
	}
}

// TestBackupIncludesNormalizedIndexAndStoreIsDurable (AC-1, AC-3): migration
// 0016 leaves existing runs NULL; after normalization, `faro maintenance backup`
// copies the normalized index columns into the SQLite backup and GC past
// cli_log_retention_days never removes the normalized object.
func TestBackupIncludesNormalizedIndexAndStoreIsDurable(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &normRunSeed{
		id: "0193a1b2-0000-7000-8000-000000060661", created: "0193a1b2-0000-7000-8000-000000060671",
		attempt: 1, endedDaysAgo: 40, cli: "codex",
		stdouts: [][]byte{shipped.Read(t, "testdata/codex/structured-ok.stdout.jsonl")},
	}
	f.seedNormRun(t, db, task, r)

	// Migration leaves existing rows NULL until normalized.
	var normSHA, normVer sql.NullString
	var normBytes sql.NullInt64
	must(t, db.QueryRowContext(t.Context(),
		`SELECT normalized_sha256, normalized_bytes, transcript_normalizer FROM stage_runs WHERE id=?`, r.id).
		Scan(&normSHA, &normBytes, &normVer))
	if normSHA.Valid || normBytes.Valid || normVer.Valid {
		t.Fatalf("new run has non-null normalized columns before normalization: (%v, %v, %v)", normSHA, normBytes, normVer)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, res := normalizeOutcome(t, f)
	if !ok || res.Normalized != 1 {
		t.Fatalf("normalize ok=%v result=%+v, want 1 normalized", ok, res)
	}
	ref := stageRun(t, f, r.id).NormalizedTranscript
	if ref == nil {
		t.Fatal("normalized_transcript is nil after normalization")
	}
	objPath := f.object(string(ref.SHA256))
	objBefore := stateOf(t, objPath)

	// Nightly backup copies the DB including the normalized transcript index columns.
	backup := finishedMaintenance(t, f.cliOK(t, nil, nil, "maintenance", "backup"), contract.MaintenanceKindBackup).Backup
	if backup == nil || !backup.IntegrityOk {
		t.Fatalf("backup failed: %+v", backup)
	}
	uri := url.URL{Scheme: "file", Path: string(backup.Path), RawQuery: "mode=ro&immutable=1"}
	bkDB, err := sql.Open("sqlite", uri.String())
	must(t, err)
	defer func() { _ = bkDB.Close() }()
	var bkSHA, bkVer string
	var bkBytes int
	must(t, bkDB.QueryRowContext(t.Context(),
		`SELECT normalized_sha256, normalized_bytes, transcript_normalizer FROM stage_runs WHERE id=?`, r.id).
		Scan(&bkSHA, &bkBytes, &bkVer))
	if bkSHA != string(ref.SHA256) || bkBytes != ref.Bytes || bkVer != ref.Normalizer {
		t.Errorf("backup index = (%s, %d, %s), want (%s, %d, %s)", bkSHA, bkBytes, bkVer, ref.SHA256, ref.Bytes, ref.Normalizer)
	}

	// GC past retention removes stderr only and keeps the normalized object intact.
	gcOK, gcRes := gcOutcome(t, f)
	if !gcOK || removalsFailed(gcRes) != 0 {
		t.Fatalf("gc ok=%v result=%+v", gcOK, gcRes)
	}
	if !exists(t, objPath) || stateOf(t, objPath) != objBefore {
		t.Errorf("gc changed or removed normalized object %s", objPath)
	}
}
