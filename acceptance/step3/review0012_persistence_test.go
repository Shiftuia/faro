package step3_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Shiftuia/faro/contract"
)

func TestAgentResultStringsAreValidated(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  contract.StageOutcome
		edit func(map[string]any)
	}{
		{"typed document with invalid UTF-8", contract.StageOutcomeDone, func(b map[string]any) {
			b["document_md"] = "# Notes\nBad byte: \xff"
		}},
		{"research summary with DEL", contract.StageOutcomeDone, func(b map[string]any) {
			b["summary"] = "A summary\x7f with a control character."
		}},
		{"research source note with NUL", contract.StageOutcomeDone, func(b map[string]any) {
			b["sources"].([]any)[0].(map[string]any)["note"] = "Read \x00 section 8."
		}},
		{"research finding evidence with escape", contract.StageOutcomeDone, func(b map[string]any) {
			b["findings"].([]any)[0].(map[string]any)["evidence"] = "Line \x1b 4."
		}},
		{"typed open question with NUL", contract.StageOutcomeDone, func(b map[string]any) {
			b["open_questions"] = []string{"Open\x00 question?"}
		}},
		{"decision question with bell", contract.StageOutcomeBlocked, func(b map[string]any) {
			b["question"].(map[string]any)["text"] = "Which one\x07?"
		}},
		{"decision option label with escape", contract.StageOutcomeBlocked, func(b map[string]any) {
			b["question"].(map[string]any)["options"].([]any)[0].(map[string]any)["label"] = "Take\x1b this option"
		}},
		{"delivery ref with NUL", contract.StageOutcomeDelivered, func(b map[string]any) {
			b["ref"] = "notes/a\x00b.md"
		}},
		{"delivery ref with escape", contract.StageOutcomeDelivered, func(b map[string]any) {
			b["ref"] = "notes/a\x1bb.md"
		}},
		{"delivery commit with NUL", contract.StageOutcomeDelivered, func(b map[string]any) {
			sha := b["commit"].(string)
			b["commit"] = sha[:20] + "\x00" + sha[21:]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			var run contract.UUID
			if tc.key == contract.StageOutcomeDelivered {
				_, run = w.toDeliverRunning()
			} else {
				run = w.toRunning()
			}
			in := w.endedOK(run, tc.key)
			report := in.Payload.(contract.EventPayloadStageRunEnded)
			example := terminalExample(t)
			report.Invocations, report.Transcript = example.Invocations, example.Transcript
			tc.edit(report.Result.Body)
			in.Payload = report
			res := w.accept(in)
			mustInvalidOutputPath(t, w, res, run)
			if w.task().Outcome != nil || w.run(run).ResultSchema != nil {
				t.Fatal("invalid_output recorded a task outcome or result schema")
			}
		})
	}

	t.Run("Unicode Markdown and line breaks", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		in := w.endedOK(run, contract.StageOutcomeDone)
		report := in.Payload.(contract.EventPayloadStageRunEnded)
		const doc = "# Reclaim / Восстановление\n\n1. Resolve the lease.\n"
		report.Result.Body["document_md"] = doc
		expectValidEnvelope(t, in)
		w.accept(in)
		rec := w.run(run)
		if rec.State != contract.StageRunStateSucceeded || rec.Result == nil || (*rec.Result)["document_md"] != doc {
			t.Fatalf("wanted the original Markdown in a successful run, got %+v", rec)
		}
	})
}

func TestStoredResultWithInvalidTextFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, document string }{
		{"invalid UTF-8", "Before \xff after"},
		{"embedded NUL", "Before \x00 after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			w.accept(w.endedOK(run, contract.StageOutcomeDone))
			(*w.find(run).Result)["document_md"] = tc.document
			// Pass the typed aggregate directly. A JSON round-trip would replace the invalid UTF-8.
			if res := w.try(w.admitted(w.last(), true)); res.err == nil {
				t.Fatal("Apply accepted a stored result with invalid document text")
			}
		})
	}
}

func TestTerminalTranscriptPathFitsMigration(t *testing.T) {
	for _, name := range []string{"absolute path", "relative path"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			in := w.endedOK(run, contract.StageOutcomeDone)
			report := terminalExample(t)
			if name == "relative path" {
				report.Transcript.Path = "transcript.jsonl"
			}
			in.Payload = report
			expectValidEnvelope(t, in)
			res := w.accept(in)
			closes(t, res.out, run, *in.Event.CausationID)
			rec := w.run(run)
			if name == "relative path" {
				if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil ||
					*rec.FailureClass != contract.FailureClassProtocolError || rec.Transcript != nil ||
					rec.Result != nil || rec.ResultSchema != nil || rec.RoutingKey != nil {
					t.Errorf("relative transcript must settle as protocol_error with no transcript or result, got %s", describe(in, res.out))
				}
				if len(derivedOf[contract.EventPayloadStageRunCreated](res.out)) != 0 {
					t.Error("relative transcript created a successor run")
				}
				gate := w.openGate()
				if gate == nil || gate.Kind != contract.GateKindFailure || gate.Context.FailureClass == nil ||
					*gate.Context.FailureClass != contract.FailureClassProtocolError {
					t.Errorf("relative transcript must open a protocol_error failure gate, got %+v", gate)
				}
			} else if rec.State != contract.StageRunStateSucceeded || !jsonEqual(t, rec.Transcript, report.Transcript) {
				t.Errorf("absolute transcript must be preserved in a successful run, got %+v", rec)
			}
			persistTerminalRun(t, rec)
		})
	}
}

// Persist the terminal run projection against the real DDL with its foreign keys enabled.
func persistTerminalRun(t *testing.T, rec contract.StageRunRecord) {
	t.Helper()
	src := readFile(t, filepath.Join(repoRoot, "db", "migrations", "0001_init.sql"))
	up, _, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("initial migration is missing its Down marker")
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON;\n"+up); err != nil {
		t.Fatalf("apply initial migration: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("write terminal projection: %v\n%s", err, query)
		}
	}
	const workTypeSHA = "1111111111111111111111111111111111111111111111111111111111111111"
	event := uuid7(nsInput, 1)
	execSQL(`INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, ?, 'config.applied', 'system', 'test', '{}')`, event, rec.CreatedAt)
	execSQL(`INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id)
		VALUES (?, 'research', 1, '{}', ?)`, workTypeSHA, event)
	execSQL(`INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json,
		title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at)
		VALUES (?, 1, 'human', 'test', 'submit', ?, '{}', 'Research', ?, 'p2', 'S', 'running', ?, 1, ?, ?)`,
		rec.TaskID, workTypeSHA, workTypeSHA, rec.CreatedAt, rec.CreatedAt, rec.EndedAt)

	var resultJSON any
	if rec.Result != nil {
		resultJSON = string(mustJSON(t, rec.Result))
	}
	var path, sha, size, start, end any
	if ref := rec.Transcript; ref != nil {
		path, sha, size, start, end = ref.Path, ref.SHA256, ref.Bytes, ref.OffsetStart, ref.OffsetEnd
	}
	execSQL(`INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, ended_at,
		running_s, stop_cause, failure_class, failure_signature, result_schema, result_json, routing_key, tree_sha,
		transcript_path, transcript_sha256, transcript_bytes, transcript_offset_start, transcript_offset_end)
		VALUES (?, ?, ?, ?, ?, ?, 2, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.TaskID, rec.Stage, rec.Kind, rec.Attempt, rec.State, rec.CreatedAt, rec.EndedAt, rec.RunningS,
		rec.StopCause, rec.FailureClass, rec.FailureSignature, rec.ResultSchema, resultJSON, rec.RoutingKey, rec.TreeSHA,
		path, sha, size, start, end)
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit terminal projection: %v", err)
	}
}
