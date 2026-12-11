package h2_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/resultschema"
)

func TestH2_AC_9_UnifiedIdempotencyLookupAndRejectionMapping(t *testing.T) {
	t.Run("actor and key lookup", func(t *testing.T) {
		db := database(t)
		const switchBody = `{"kind":"pause","value":1,"reason":"Hold intake"}`
		const submitBody = `{"spec":{"title":"Research"},"submit_sha256":"original"}`
		const rejectedBody = `{"rejected_kind":"task.cancelled","reason_code":"unknown_entity","detail":null}`
		add := func(id int, actor, key, kind string, taskID any, payload string) {
			execSQL(t, db, `INSERT INTO events (id, ts, kind, task_id, actor_kind, actor_id, idempotency_key, payload_json)
				VALUES (?, ?, ?, ?, 'human', ?, ?, ?)`, uuid(id), at, kind, taskID, actor, key, payload)
		}
		add(1, "reviewer", "switch-first", "switch.set", nil, switchBody)
		add(2, "reviewer", "submit-first", "task.submitted", uuid(100), submitBody)
		add(3, "reviewer", "rejected", "task.cancelled", uuid(101), `{"reason":"Cancel"}`)
		add(4, "another-reviewer", "switch-first", "task.submitted", uuid(102), submitBody)
		execSQL(t, db, `INSERT INTO events (id, ts, kind, task_id, actor_kind, actor_id, causation_id, causation_kind, payload_json)
			VALUES (?, ?, 'event.rejected', ?, 'system', 'faro', ?, 'event', ?)`, uuid(5), at, uuid(101), uuid(3), rejectedBody)
		// A causally related event of another kind must not be returned as a rejection.
		execSQL(t, db, `INSERT INTO events (id, ts, kind, task_id, actor_kind, actor_id, causation_id, causation_kind, payload_json)
			VALUES (?, ?, 'task.state_changed', ?, 'system', 'faro', ?, 'event', '{}')`, uuid(6), at, uuid(100), uuid(2))

		q, _ := namedSQL(t, "queue", "EventByIdempotencyKey")
		lookup := func(actor, key string) map[string]any {
			return oneRow(t, readRows(t, db, q, sql.Named("actor_kind", "human"), sql.Named("actor_id", actor), sql.Named("idempotency_key", key)))
		}
		for _, c := range []struct {
			actor, key, stored, incoming, payload string
			n                                     int
			taskID, rejection                     any
		}{
			{"reviewer", "switch-first", "switch.set", "task.submitted", switchBody, 1, nil, nil},
			{"reviewer", "submit-first", "task.submitted", "switch.set", submitBody, 2, uuid(100), nil},
			{"reviewer", "rejected", "task.cancelled", "task.cancelled", `{"reason":"Cancel"}`, 3, uuid(101), rejectedBody},
			{"another-reviewer", "switch-first", "task.submitted", "task.submitted", submitBody, 4, uuid(102), nil},
		} {
			row := lookup(c.actor, c.key)
			equal(t, c.key+" lookup", row, map[string]any{"id": uuid(c.n), "seq": int64(c.n), "kind": c.stored,
				"task_id": c.taskID, "payload_json": c.payload, "rejected_payload_json": c.rejection})
			if c.stored != c.incoming && row["kind"] == c.incoming {
				t.Errorf("%s: lookup failed to identify the cross-endpoint collision before insert", c.key)
			}
		}
	})
	t.Run("HTTP rejection mapping", func(t *testing.T) {
		api := schema(t, "api-write")
		statuses := field(api, "$defs", "error", "x-faro-http-status")
		for code, status := range map[string]float64{
			"schema_invalid": 422, "invalid_transition": 409, "not_allowed_actor": 403, "gate_closed": 409,
			"unknown_option": 422, "paused": 409, "unknown_task": 404, "not_found": 404, "idempotency_conflict": 409,
		} {
			equal(t, code+" HTTP status", field(statuses, code), status)
		}
		// H2 requires a mapping note. Its prose or JSON representation is a contract documentation choice.
		raw := string(repoFile(t, "contracts/api-write.v1.json"))
		for _, token := range []string{"event.rejected", "reason_code", "unknown_entity"} {
			if !strings.Contains(raw, token) {
				t.Errorf("write API schema is missing %q in its rejection mapping", token)
			}
		}
		for _, endpoint := range [][]string{{"task.cancelled", "unknown_task"}, {"gate.answered", "not_found"}} {
			if !strings.Contains(raw, endpoint[0]) || !strings.Contains(raw, endpoint[1]) {
				t.Errorf("write API schema must document unknown_entity for %s as %s", endpoint[0], endpoint[1])
			}
		}
	})
}

func TestH2_AC_10_SchemaSQLParityAndStep3CarryOvers(t *testing.T) {
	t.Run("NUL boundary", func(t *testing.T) {
		db := database(t)
		id := taskRow(t, db)
		gateRow(t, db, id)
		switchRow(t, db, 3, nil, nil)
		event := eventRow(t, db, 4, "alert.raised", at, "{}")
		execSQL(t, db, `INSERT INTO alerts (id, kind, subject, severity, raised_event_id)
			VALUES (?, 'broker_unreachable', 'host', 'warning', ?)`, uuid(5), event)
		for _, target := range []struct{ table, col string }{
			{"tasks", "title"}, {"gates", "question"}, {"switches", "reason"}, {"alerts", "subject"},
		} {
			t.Run(target.table+"."+target.col, func(t *testing.T) {
				update := "UPDATE " + target.table + " SET " + target.col + " = ?"
				execSQL(t, db, update, "Ресурс")
				expectConstraint(t, db, checkConstraint, update, "\x00ordinary text")
			})
		}
	})
	t.Run("safe declaration version", checkVersionBound)
	t.Run("research length keywords", checkResearchLengthKeywords)
	t.Run("decision option relationships", checkDecisionOptionRelationships)
	t.Run("gate generator validation", checkGateGenerator)
	t.Run("key rule ownership", checkKeyRuleOwnership)
	t.Run("failure gate example labels", func(t *testing.T) {
		options := field(schema(t, "gate"), "x-faro-gate-kinds", "failure", "options")
		for _, file := range []string{"gate.failure", "gate.failure-extend-budget"} {
			gate := readJSON[contract.GateRecord](t, instance(t, file))
			if len(gate.Options) == 0 {
				t.Fatalf("missing options in %s", file)
			}
			for _, option := range gate.Options {
				equal(t, file+" "+string(option.ID)+" label", string(option.Label), field(options, string(option.ID), "label"))
			}
		}
	})
}

func checkVersionBound(t *testing.T) {
	submitted := readJSON[map[string]any](t, instance(t, "event.task-submitted"))
	ref := field(submitted, "payload", "work_type").(map[string]any)
	const boundary = int64(9007199254740991)
	for _, check := range []struct {
		file, key string
		object    map[string]any
		path      []string
		doc       map[string]any
	}{
		{"work-type", "faro/work-type.v2", readJSON[map[string]any](t, shipped.WorkType(t, "research")),
			[]string{"properties", "version", "maximum"}, nil},
		{"common", "faro/event.v1", submitted, []string{"$defs", "work_type_ref", "properties", "version", "maximum"}, ref},
	} {
		equal(t, check.file+" version maximum", field(schema(t, check.file), check.path...), float64(boundary))
		version := check.doc
		if version == nil {
			version = check.object
		}
		version["version"] = boundary
		if _, err := decode.DecodeWithLimit(check.key, jsonBytes(t, check.object), 0); err != nil {
			t.Errorf("%s rejects the largest safe version: %v", check.key, err)
		}
		version["version"] = boundary + 1
		if _, err := decode.DecodeWithLimit(check.key, jsonBytes(t, check.object), 0); err == nil {
			t.Errorf("%s accepts version 2^53", check.key)
		}
	}
	db := database(t)
	taskRow(t, db)
	execSQL(t, db, "UPDATE work_types SET version = ?", boundary)
	expectConstraint(t, db, checkConstraint, "UPDATE work_types SET version = ?", boundary+1)

	examples, err := filepath.Glob("../../contracts/examples/*.invalid.json")
	if err != nil {
		t.Fatal(err)
	}
	var hasExample bool
	for _, path := range examples {
		doc := readJSON[map[string]any](t, repoFile(t, "contracts/examples/"+filepath.Base(path)))
		if doc["schema"] == "faro/work-type.v2" && doc["valid"] == false &&
			(field(doc, "instance", "version") == float64(boundary+1) || field(doc, "patch", "version") == float64(boundary+1)) {
			hasExample = true
		}
	}
	if !hasExample {
		t.Error("missing invalid work-type example at version 2^53")
	}
}

func blockedResult(t *testing.T) map[string]any {
	t.Helper()
	body := shipped.ResearchDone[map[string]any](t)
	body["status"] = "blocked"
	body["question"] = map[string]any{"text": "Continue?", "options": []any{map[string]any{"id": "go", "label": "Go"}}, "default_option": "go"}
	return body
}

// checkResearchLengthKeywords: the envelope's question bounds, as the shipped research schema names them, are
// enforced in Unicode characters by the loaded schema.
func checkResearchLengthKeywords(t *testing.T) {
	questionSchema := field(schema(t, "result-envelope"), "$defs", "question", "properties")
	research, err := resultschema.Parse("result.research.v2.json", shipped.Schemas(t)["schemas/result.research.v2.json"])
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		name string
		max  int
		node any
		edit func(question map[string]any, text string)
	}{
		{"question text", 4000, field(questionSchema, "text"), func(q map[string]any, s string) { q["text"] = s }},
		{"option ID", 64, field(questionSchema, "options", "items", "properties", "id"), func(q map[string]any, s string) {
			q["options"].([]any)[0].(map[string]any)["id"] = s
			q["default_option"] = s
		}},
		{"option label", 200, field(questionSchema, "options", "items", "properties", "label"),
			func(q map[string]any, s string) { q["options"].([]any)[0].(map[string]any)["label"] = s }},
	} {
		t.Run(p.name, func(t *testing.T) {
			equal(t, "minLength keyword", field(p.node, "minLength"), float64(1))
			equal(t, "maxLength keyword", field(p.node, "maxLength"), float64(p.max))
			body := blockedResult(t)
			q := body["question"].(map[string]any)
			for _, n := range []int{0, 1, p.max, p.max + 1} {
				p.edit(q, strings.Repeat("я", n))
				broken := research.Validate(jsonBytes(t, body), false)
				if inBounds := n >= 1 && n <= p.max; inBounds != (len(broken) == 0) {
					t.Errorf("research schema at %d Unicode characters (bounds 1..%d): %v", n, p.max, broken)
				}
			}
		})
	}
}

func checkDecisionOptionRelationships(t *testing.T) {
	// An unfit question is invalid_output, which the ladder retries once (task 8796): no gate, the stage's next run.
	const retried = contract.GateKind("")
	for _, p := range []struct {
		name string
		edit func(map[string]any)
		want contract.GateKind
	}{
		{"valid", func(map[string]any) {}, contract.GateKindDecision},
		{"duplicate ID with a different label", func(q map[string]any) {
			q["options"] = append(q["options"].([]any), map[string]any{"id": "go", "label": "Different"})
		}, retried},
		{"default missing from the options", func(q map[string]any) { q["default_option"] = "use-backup" }, retried},
		{"reserved cancel without auto default", func(q map[string]any) { q["default_option"] = "cancel" }, retried},
	} {
		t.Run(p.name, func(t *testing.T) {
			f := newTaskFixture(t)
			f.claim()
			f.start()
			report := endResult(t, "event.stage-run-ended-succeeded")
			report.Invocations, report.Transcript = []contract.Invocation{}, nil
			report.Result.Body = blockedResult(t)
			report.Result.RoutingKey = contract.StageOutcomeBlocked
			p.edit(report.Result.Body["question"].(map[string]any))
			out := f.ended(f.state.Runs[0].Record.ID, report)
			if p.want == retried {
				equal(t, "classification", out.State.Runs[0].Record.FailureClass, ptr(contract.FailureClassInvalidOutput))
				if len(out.State.Gates) != 0 || len(out.State.Runs) != 2 || out.State.Runs[1].Record.Attempt != 2 {
					t.Fatalf("expected the stage's retry and no gate, got gates %v and %d runs", out.State.Gates, len(out.State.Runs))
				}
				return
			}
			if len(out.State.Gates) != 1 {
				t.Fatalf("expected one gate, got %v", out.State.Gates)
			}
			equal(t, "gate kind", out.State.Gates[0].Kind, p.want)
		})
	}
}
