package acceptance_test

// Strictness of the decoders beyond the committed invalid examples (fail closed; hostres reviews 0005–0007,
// binding here by brief f3-01a). Each mutation starts from a valid document, changes one thing, and must be
// rejected. Every schema-level row was checked against the schemas (draft 2020-12, the structural formats of
// validate_contracts.py plus uuidv7, `maximum` on every integer, hostres at the new pin) before it was committed,
// so no row asks for more than the contract says once step 1 lands.

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

const unknownMember = "x_unknown_acceptance"

// These example objects contain a typed result whose schema is named by the
// enclosing record. The transport envelope treats the body as data. The unknown
// form keeps a stored document today's schema refuses whole, as data.
var openObjects = map[string]string{
	"examples/delivery.delivered.json":                "/detail",
	"examples/delivery.recovered.json":                "/detail",
	"examples/event.config-applied-unknown-form.json": "/payload/unknown_form",
	"examples/event.stage-run-batched-settled.json":   "/payload/result/body",
	"examples/event.stage-run-ended-succeeded.json":   "/payload/result/body",
	"examples/job.deliver-vault.json":                 "/spec/deliver/result/body",
	"examples/run-manifest.research.json":             "/stage_run/result",
	"examples/stage-run.research.json":                "/result",
}

// mapObjects hold data keys (role, capacity and image ids), not member names; renaming a key names another row.
var mapObjects = map[string][]string{
	"examples/config.example.json":           {"/roles", "/capacity", "/images"},
	"examples/config.landing-batch-max.json": {"/roles", "/capacity", "/images"},
	"examples/config.pilot.json":             {"/roles", "/capacity", "/images"},
	"examples/config.opencode.json":      {"/roles", "/capacity", "/images"},
	"examples/config.billing.json":        {"/roles", "/capacity", "/images"},
	"examples/event.config-applied.json":  {"/payload/config/roles", "/payload/config/capacity", "/payload/config/images"},
	"examples/model-catalog.efforts.json": {"/models/0/efforts", "/models/1/efforts"},
}

// keyedByData reports whether the object at ptr is keyed by data rather than member names: the mapObjects rows,
// and a work-type stage's agent.outcomes, keyed by the outcome names its result schema defines. The rule objects
// under it keep their member names.
func keyedByData(doc, ptr string) bool {
	return slices.Contains(mapObjects[doc], ptr) ||
		strings.HasPrefix(doc, "config/work-types/") && strings.HasPrefix(ptr, "/stages/") &&
			strings.HasSuffix(ptr, "/agent/outcomes") && strings.Count(ptr, "/") == 4
}

func under(ptr, prefix string) bool {
	return prefix != "" && (ptr == prefix || strings.HasPrefix(ptr, prefix+"/"))
}

func openValue(doc, ptr string) bool {
	if under(ptr, openObjects[doc]) {
		return true
	}
	path := ptr + "/"
	// A declaration stage's params belong to the workspace kind or Deliverer that reads them, not to the schema.
	return strings.Contains(path, "/broker_ref/") || strings.Contains(path, "/capacity/ref/") ||
		strings.HasPrefix(doc, "config/work-types/") && strings.Contains(path, "/params/")
}

func TestBrokerReferenceRoundTripsOpaqueJSON(t *testing.T) {
	const ref = `{"reservation":[1,"0193a1b2-c3d4-4e5f-8a9b-000000000001",{"vendor_field":true}]}`
	in, out, err := mutateAndDecode(t, "event.stage-run-started.json", "/payload/broker_ref", ref)
	if err != nil {
		t.Fatalf("opaque broker reference: %v", err)
	}
	if diff := jsonDiff("", dig(in, "payload", "broker_ref"), dig(out, "payload", "broker_ref"), nil); diff != "" {
		t.Errorf("opaque broker reference changed on round trip: %s", diff)
	}
}

// TestBrokerReferenceKeepsExactBytes pins the opaque bytes at the typed decoder boundary.
func TestBrokerReferenceKeepsExactBytes(t *testing.T) {
	const marker = `"replace-with-opaque-reference"`
	const ref = `{ "z" : [ 1e+02, {"\u0061":"\u0042"} ], "a" : true }`
	ex := exampleNamed(t, "event.stage-run-started.json")
	doc := deepCopy(ex.instance)
	if _, err := setPointer(doc, "/payload/broker_ref", "replace-with-opaque-reference"); err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(string(mustMarshal(t, dig(doc, "payload"))), marker, ref, 1)
	decoded, err := decode.Decode("faro/event.v1#/$defs/payload/stage_run_started", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	payload := decoded.(*contract.EventPayloadStageRunStarted)
	if payload.BrokerRef == nil {
		t.Fatal("decoded start lost its broker reference")
	}
	if got := string(*payload.BrokerRef); got != ref {
		t.Fatalf("decoded broker reference = %q, want exact bytes %q", got, ref)
	}
}

// TestUnknownMembersRejectedAtEveryDepth adds one unknown member to every object of every valid document.
// INV-4
func TestUnknownMembersRejectedAtEveryDepth(t *testing.T) {
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ptrs []string
			objectPointers(d.instance, "", &ptrs)
			for _, ptr := range ptrs {
				if openValue(d.id, ptr) {
					continue
				}
				doc := deepCopy(d.instance)
				obj, err := getPointer(doc, ptr)
				if err != nil {
					t.Fatal(err)
				}
				object(obj)[unknownMember] = 1
				expectReject(t, dec, mustMarshal(t, doc), "an unknown member at "+ptrOrRoot(ptr))
			}
		})
	}
}

// TestMemberNamesAreCaseSensitive renames each member of every object to another case. encoding/json v1 matches
// names case-insensitively; the strict decoder must not.
// INV-4
func TestMemberNamesAreCaseSensitive(t *testing.T) {
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ptrs []string
			objectPointers(d.instance, "", &ptrs)
			for _, ptr := range ptrs {
				if openValue(d.id, ptr) || keyedByData(d.id, ptr) {
					continue
				}
				obj, _ := getPointer(d.instance, ptr)
				for key := range object(obj) {
					renamed := strings.ToUpper(key)
					if renamed == key {
						renamed = strings.ToLower(key)
					}
					if renamed == key {
						continue
					}
					doc := deepCopy(d.instance)
					target, _ := getPointer(doc, ptr)
					m := object(target)
					m[renamed] = m[key]
					delete(m, key)
					expectReject(t, dec, mustMarshal(t, doc), "member "+renamed+" in place of "+key+" at "+ptrOrRoot(ptr))
				}
			}
		})
	}
}

// enumLeaves are enum-valued string members of valid examples; one or more per enum that the examples use.
var enumLeaves = []struct{ file, ptr string }{
	{"api.error-conflict.json", "/code"},
	{"api.health.json", "/status"},
	{"api.health.json", "/broker/health"},
	{"api.intake-response.json", "/state"},
	{"api.queue-retry-backoff.json", "/stage_runs/0/kind"},
	{"api.queue-retry-backoff.json", "/stage_runs/0/state"},
	{"api.queue-retry-backoff.json", "/stage_runs/0/waits/0/kind"},
	{"api.switch-pause.json", "/kind"},
	{"api.task-list.json", "/items/0/priority_class"},
	{"api.task-list.json", "/items/0/state"},
	{"command.run-maintenance-gc.json", "/kind"},
	{"command.run-maintenance-gc.json", "/payload/kind"},
	{"command.run-maintenance-gc.json", "/payload/trigger"},
	{"command.start-job.json", "/payload/job/kind"},
	{"command.start-job.json", "/payload/job/repos/0/kind"},
	{"command.start-job.json", "/payload/job/spec/agent/output_mode"},
	{"command.start-job.json", "/payload/job/spec/agent/permissions/0"},
	{"command.start-job.json", "/payload/job/spec/agent/route/source"},
	{"command.start-job.json", "/payload/job/spec/agent/session/mode"},
	{"command.start-job.json", "/payload/job/spec/type"},
	{"command.start-job.json", "/payload/job/workspace_kind"},
	{"command.stop-job.json", "/payload/cause"},
	{"config.example.json", "/clients/0/actor/kind"},
	{"config.example.json", "/clients/0/may/0"},
	{"config.example.json", "/observability/log_level"},
	{"config.opencode.json", "/routing/table/1/candidates/0/data_use"},
	{"repo-contract.opencode.json", "/model_data_use"},
	{"delivery.delivered.json", "/status"},
	{"event.command-finished-gc.json", "/causation_kind"},
	{"event.command-finished-gc.json", "/payload/kind"},
	{"event.command-finished-gc.json", "/payload/result/kind"},
	{"event.event-rejected-unknown-kind.json", "/payload/reason_code"},
	{"event.broker-event-imported.json", "/payload/event/severity"},
	{"event.stage-run-created-retry.json", "/payload/kind"},
	{"event.stage-run-ended-failed-limit.json", "/payload/invocations/0/kind"},
	{"event.stage-run-ended-failed-limit.json", "/payload/state"},
	{"event.stage-run-capacity-observed.json", "/payload/capacity/reason"},
	{"event.stage-run-capacity-observed.json", "/payload/capacity/status"},
	{"event.switch-set-expired.json", "/payload/cause"},
	{"event.switch-set-expired.json", "/payload/kind"},
	{"event.task-state-changed.json", "/kind"},
	{"event.task-state-changed.json", "/payload/cause"},
	{"event.task-state-changed.json", "/payload/from"},
	{"event.task-state-changed.json", "/payload/to"},
	{"event.task-submitted.json", "/actor/kind"},
	{"event.task-submitted.json", "/payload/spec/priority_class"},
	{"gate.decision.json", "/context/source"},
	{"gate.decision.json", "/kind"},
	{"gate.decision.json", "/options/0/effect"},
	{"gate.decision.json", "/state"},
	{"gate.failure.json", "/options/1/id"},
	{"stage-run.research.json", "/capacity/reason"},
	{"stage-run.research.json", "/capacity/status"},
	{"job.deliver-vault.json", "/workspace_kind"},
	{"run-manifest.research.json", "/stage_run/state"},
	{"stage-run.research.json", "/invocations/0/kind"},
	{"stage-run.research.json", "/route/source"},
	{"stage-run.waiting-retry.json", "/state"},
	{"task-spec.research.json", "/repos/0/kind"},
}

// openLeaves are members whose vocabulary is open (x-faro-ref): a key the reference data registers, so
// decoding takes any key and the store, config load or intake refuses an unregistered one.
var openLeaves = []struct{ file, ptr string }{
	{"api.health.json", "/runners/0/cli"},
	{"command.start-job.json", "/payload/job/spec/agent/result/id"},
	{"command.start-job.json", "/payload/job/spec/agent/route/cli"},
	{"command.start-job.json", "/payload/job/spec/agent/route/effort"},
	{"config.example.json", "/routing/table/0/candidates/0/effort"},
	{"event.stage-run-created-retry.json", "/payload/inputs/previous_failure"},
	{"event.stage-run-ended-failed-limit.json", "/payload/failure/class"},
	{"event.stage-run-ended-succeeded.json", "/payload/result/routing_key"},
	{"event.task-state-changed.json", "/payload/outcome/code"},
	{"gate.failure.json", "/context/failure_class"},
	{"job.deliver-vault.json", "/spec/deliver/result/routing_key"},
	{"job.deliver-vault.json", "/spec/deliver/result/schema"},
	{"run-manifest.research.json", "/stage_run/result_schema"},
	{"stage-run.research.json", "/routing_key"},
}

// TestOpenVocabulariesDecodeAsKeys: an open member decodes with a value no build knows, and still refuses one
// longer than a key.
// INV-3
func TestOpenVocabulariesDecodeAsKeys(t *testing.T) {
	for _, row := range openLeaves {
		t.Run(row.file+"#"+row.ptr, func(t *testing.T) {
			ex := exampleNamed(t, row.file)
			for value, accepted := range map[string]bool{"zz_not_registered": true, strings.Repeat("k", 65): false} {
				doc := deepCopy(ex.instance)
				if _, err := setPointer(doc, row.ptr, value); err != nil {
					t.Fatal(err)
				}
				if _, err := decoderFor(t, ex.schema)(mustMarshal(t, doc)); (err == nil) != accepted {
					t.Errorf("value of %d bytes: decode error %v, want accepted %t", len(value), err, accepted)
				}
			}
		})
	}
}

// TestUnknownEnumValuesRejected replaces enum values with one outside the enum.
// INV-3
func TestUnknownEnumValuesRejected(t *testing.T) {
	for _, row := range enumLeaves {
		t.Run(row.file+"#"+row.ptr, func(t *testing.T) {
			ex := exampleNamed(t, row.file)
			doc := deepCopy(ex.instance)
			old, err := getPointer(doc, row.ptr)
			if err != nil {
				t.Fatal(err)
			}
			if _, isString := old.(string); !isString {
				t.Fatalf("%s is a %s, not an enum string", row.ptr, kindOf(old))
			}
			if _, err := setPointer(doc, row.ptr, "zz_not_in_enum"); err != nil {
				t.Fatal(err)
			}
			expectReject(t, decoderFor(t, ex.schema), mustMarshal(t, doc), "zz_not_in_enum at "+row.ptr+" (was "+old.(string)+")")
		})
	}
}

// TestEveryIntegerIsBoundedAndIntegral sets every integer member of every valid document to 2^63 (above any
// `maximum` ≤ 2^63−1 and outside int64) and to 1.5. Both must be rejected. This is the behavioural side of
// "maximum on every integer" (TestEveryIntegerHasMaximum).
func TestEveryIntegerIsBoundedAndIntegral(t *testing.T) {
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ls []leaf
			leaves(d.instance, "", &ls)
			for _, l := range ls {
				if !isIntegerNumber(l.val) || openValue(d.id, l.ptr) {
					continue
				}
				for _, bad := range []string{"9223372036854775808", "1.5"} {
					doc := deepCopy(d.instance)
					if _, err := setPointer(doc, l.ptr, mustParseJSON(t, "number", []byte(bad))); err != nil {
						t.Fatal(err)
					}
					expectReject(t, dec, mustMarshal(t, doc), bad+" at "+l.ptr)
				}
			}
		})
	}
}

// formatAndBoundRows set one member of a valid example to raw JSON that breaks a rule of its schema.
var formatAndBoundRows = []struct{ file, ptr, value, why string }{
	{"event.task-submitted.json", "/seq", `0`, "seq minimum 1"},
	{"event.task-submitted.json", "/seq", `"1"`, "integer, not string"},
	{"event.task-submitted.json", "/ts", `"2026-13-01T00:00:00Z"`, "date-time: month 13"},
	{"event.task-submitted.json", "/ts", `"2026-11-26 10:00:00Z"`, "date-time: T separator"},
	{"event.task-submitted.json", "/ts", `"2026-11-26T10:00:00"`, "date-time: offset required"},
	{"event.task-submitted.json", "/ts", `"yesterday"`, "date-time"},
	{"event.task-submitted.json", "/id", `"0193a1b2-c3d4-7e5f-8a9b-00000000040z"`, "uuid: hex digits only"},
	{"event.task-submitted.json", "/id", `"0193a1b2c3d4-7e5f-8a9b-000000000400-"`, "uuid: 8-4-4-4-12 groups"},
	{"event.task-submitted.json", "/id", `"not-a-uuid"`, "uuid"},
	{"event.task-submitted.json", "/actor", `null`, "actor is required and not nullable"},
	{"event.task-submitted.json", "/payload", `[]`, "payload is an object"},
	{"event.task-submitted.json", "/schema", `"faro.event.v2"`, "schema const"},
	{"event.broker-event-imported.json", "/payload/event/host_id", `"host_name"`, "hostname: no underscore"},
	{"event.broker-event-imported.json", "/payload/event/host_id", `"-host"`, "hostname: no leading hyphen"},
	{"event.broker-event-imported.json", "/payload/event/host_id", `""`, "host_id minLength 1"},
	{"gate.decision.json", "/allowed_actors/0", `"team/reviewer"`, "actor name cannot contain a slash"},
	{"config.example.json", "/hostres/endpoint", `"relative/path"`, "uri: scheme required"},
	{"config.example.json", "/hostres/session_ttl_s", `9`, "session_ttl_s minimum 10"},
	{"config.example.json", "/hostres/session_ttl_s", `601`, "session_ttl_s maximum 600"},
	{"config.example.json", "/limits/agent_slots", `65`, "agent_slots maximum 64"},
	{"config.opencode.json", "/routing/accounts/1/limit_reset_after_min", `0`, "limit_reset_after_min minimum 1"},
	{"config.opencode.json", "/routing/accounts/1/limit_reset_after_min", `10081`, "limit_reset_after_min maximum 10080"},
	{"task-spec.research.json", "/acceptance/0/n", `1000`, "ac_number maximum 999"},
	{"task-spec.research.json", "/title", `true`, "string, not boolean"},
	{"task-spec.research.json", "/repos", `{}`, "array, not object"},
	{"api.switch-pause.json", "/value", `65`, "switch value maximum 64"},
	{"stage-run.research.json", "/capacity/version", `-1`, "version minimum 0"},
	{"stage-run.research.json", "/capacity/settled", `1`, "boolean, not integer"},
}

// TestFormatAndBoundViolationsRejected checks the formats (uuid, date-time, hostname, uri), consts, lengths,
// integer ranges and types of the schemas through the decoders.
func TestFormatAndBoundViolationsRejected(t *testing.T) {
	for _, row := range formatAndBoundRows {
		t.Run(row.file+"#"+row.ptr+" ("+row.why+")", func(t *testing.T) {
			ex := exampleNamed(t, row.file)
			doc := deepCopy(ex.instance)
			if _, err := getPointer(doc, row.ptr); err != nil {
				t.Fatal(err)
			}
			if _, err := setPointer(doc, row.ptr, mustParseJSON(t, "value", []byte(row.value))); err != nil {
				t.Fatal(err)
			}
			expectReject(t, decoderFor(t, ex.schema), mustMarshal(t, doc), truncate(row.value)+" at "+row.ptr+" ("+row.why+")")
		})
	}
}

// notFaroIdentities are the members of valid documents that hold a UUID-shaped value but are not a Faro
// identity, such as CLI session ids
// (minted by the CLI) and the kernel boot id (a generic uuid). Every other UUIDv7 value is an identity.
var notFaroIdentities = map[string][]string{
	"examples/command.start-job.json":                       {"/payload/job/spec/agent/session/session_id"},
	"examples/command.start-job-continuation.json":          {"/payload/job/spec/agent/session/session_id"},
	"examples/event.stage-run-ended-failed-limit.json":      {"/payload/invocations/0/session_id"},
	"examples/event.stage-run-ended-limit-partial.json":     {"/payload/invocations/0/session_id"},
	"examples/event.stage-run-ended-pools.json":             {"/payload/invocations/0/session_id"},
	"examples/event.stage-run-ended-protected-partial.json": {"/payload/invocations/0/session_id"},
	"examples/event.stage-run-ended-succeeded.json":         {"/payload/invocations/0/session_id"},
	"examples/event.stage-run-started-by-stop.json":         {"/payload/session_id"},
	"examples/event.stage-run-started.json":                 {"/payload/process/boot_id", "/payload/session_id"},
	"examples/run-manifest.research.json":                   {"/stage_run/invocations/0/session_id", "/stage_run/session_id"},
	"examples/stage-run.research.json":                      {"/invocations/0/session_id", "/session_id"},
}

func notFaroIdentity(doc, ptr string) bool { return slices.Contains(notFaroIdentities[doc], ptr) }

// TestFaroIdentitiesAreUUIDv7: every UUIDv7 identity in every valid document is rejected when its version nibble
// becomes 4, its variant nibble becomes c, or it is upper-cased; the members of notFaroIdentity accept a UUIDv4.
// INV-6
func TestFaroIdentitiesAreUUIDv7(t *testing.T) {
	n := 0
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ls []leaf
			leaves(d.instance, "", &ls)
			for _, l := range ls {
				s, ok := l.val.(string)
				if !ok || len(s) != 36 || s[14] != '7' || strings.Count(s, "-") != 4 || openValue(d.id, l.ptr) {
					continue
				}
				n++
				mutate := func(v string) []byte {
					doc := deepCopy(d.instance)
					if _, err := setPointer(doc, l.ptr, v); err != nil {
						t.Fatal(err)
					}
					return mustMarshal(t, doc)
				}
				v4 := s[:14] + "4" + s[15:]
				if notFaroIdentity(d.id, l.ptr) {
					if _, err := dec(mutate(v4)); err != nil {
						t.Errorf("%s is not a faro identity but rejects a UUIDv4: %v", l.ptr, err)
					}
					continue
				}
				expectReject(t, dec, mutate(v4), "UUIDv4 "+v4+" at "+l.ptr)
				expectReject(t, dec, mutate(s[:19]+"c"+s[20:]), "variant c at "+l.ptr)
				expectReject(t, dec, mutate(strings.ToUpper(s)), "an upper-case UUID at "+l.ptr)
			}
		})
	}
	if n == 0 {
		t.Fatal("no UUIDv7 values in the valid documents")
	}
}

// TestTimestampsAreUTC: every timestamp of every valid document accepts fractional seconds and rejects a numeric
// offset, a lower-case `t` or `z`, and a space separator.
func TestTimestampsAreUTC(t *testing.T) {
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ls []leaf
			leaves(d.instance, "", &ls)
			for _, l := range ls {
				s, ok := l.val.(string)
				if !ok || len(s) < 20 || s[10] != 'T' || !strings.HasSuffix(s, "Z") || openValue(d.id, l.ptr) {
					continue
				}
				mutate := func(v string) []byte {
					doc := deepCopy(d.instance)
					if _, err := setPointer(doc, l.ptr, v); err != nil {
						t.Fatal(err)
					}
					return mustMarshal(t, doc)
				}
				body := strings.TrimSuffix(s, "Z")
				if _, _, hasFrac := strings.Cut(body, "."); !hasFrac {
					if _, err := dec(mutate(body + ".123Z")); err != nil {
						t.Errorf("%s rejects fractional seconds %s: %v", l.ptr, body+".123Z", err)
					}
				}
				expectReject(t, dec, mutate(body+"+00:00"), "a numeric offset at "+l.ptr)
				expectReject(t, dec, mutate(body+"z"), "a lower-case z at "+l.ptr)
				expectReject(t, dec, mutate(s[:10]+"t"+s[11:]), "a lower-case t at "+l.ptr)
				expectReject(t, dec, mutate(s[:10]+" "+s[11:]), "a space separator at "+l.ptr)
			}
		})
	}
}

// oneValidDocument returns examples/task-spec.research.json, an intake request (the first untrusted input faro
// decodes); its /priority_class is an enum.
func oneValidDocument(t *testing.T) document {
	t.Helper()
	for _, d := range validDocuments(t) {
		if d.id == "examples/task-spec.research.json" {
			return d
		}
	}
	t.Fatal("no valid task-spec example")
	return document{}
}

// TestInputMustBeOneJSONObject feeds every decoder inputs that are not exactly one JSON object. Surrounding
// whitespace is allowed.
// INV-4
func TestInputMustBeOneJSONObject(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range validDocuments(t) {
		if seen[d.schema] {
			continue
		}
		seen[d.schema] = true
		t.Run(d.schema, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			body := string(mustMarshal(t, d.instance))
			if _, err := dec([]byte("\n\t " + body + " \n")); err != nil {
				t.Errorf("rejected a valid document wrapped in whitespace: %v", err)
			}
			for _, input := range []string{``, ` `, `null`, `[]`, `"x"`, `1`, `true`, `{`, body + ` {}`, body + ` x`, body + body, `[` + body + `]`} {
				expectReject(t, dec, []byte(input), strconv.Quote(truncate(input)))
			}
		})
	}
}

// TestDuplicateMembersRejected repeats the first member of every object of every valid document (same value),
// which encoding/json would silently accept (last wins). One representation, no ambiguity: hostres review 0006.
// INV-4
func TestDuplicateMembersRejected(t *testing.T) {
	for _, d := range validDocuments(t) {
		t.Run(d.id, func(t *testing.T) {
			dec := decoderFor(t, d.schema)
			var ptrs []string
			objectPointers(d.instance, "", &ptrs)
			for _, ptr := range ptrs {
				obj, _ := getPointer(d.instance, ptr)
				if len(object(obj)) == 0 {
					continue
				}
				data := encodeJSON(d.instance, "", func(p string, v any) ([]byte, bool) {
					if p != ptr {
						return nil, false
					}
					m := object(v)
					k0 := slices.Sorted(maps.Keys(m))[0]
					name, _ := json.Marshal(k0)
					first := append(append(name, ':'), encodeJSON(m[k0], p+"/"+k0, nil)...)
					inner := encodeJSON(v, p, nil) // {"k0":...,...}
					return append(append([]byte{'{'}, first...), append([]byte{','}, inner[1:]...)...), true
				})
				expectReject(t, dec, data, "a duplicate member in the object at "+ptrOrRoot(ptr))
			}
		})
	}
}

// replaceFirstString builds a document whose first string leaf (in sorted member order) is replaced by raw bytes.
func replaceFirstString(t *testing.T, d document, raw []byte) []byte {
	t.Helper()
	done := false
	return encodeJSON(d.instance, "", func(_ string, v any) ([]byte, bool) {
		if _, isString := v.(string); isString && !done {
			done = true
			return raw, true
		}
		return nil, false
	})
}

// TestInvalidTextRejected: invalid UTF-8 and unpaired UTF-16 surrogate escapes are rejected before validation
// (encoding/json would replace them with U+FFFD).
// INV-4
func TestInvalidTextRejected(t *testing.T) {
	d := oneValidDocument(t)
	dec := decoderFor(t, d.schema)
	for _, raw := range []string{"\"a\xffb\"", "\"\xc3\"", "\"\xed\xa0\x80\"", `"\ud800"`, `"\udc00x"`, `"\ud800A"`} {
		expectReject(t, dec, replaceFirstString(t, d, []byte(raw)), "string "+strconv.Quote(raw))
	}
	expectReject(t, dec, append([]byte{0xff}, mustMarshal(t, d.instance)...), "a leading 0xff byte")
}

// TestLongNumberLiteralsRejected: a number literal longer than 32 bytes is rejected even when its value is valid
// (here 1, spelled with 31 trailing zero decimals, at an integer member whose minimum is at most 1).
// INV-4
func TestLongNumberLiteralsRejected(t *testing.T) {
	ex := exampleNamed(t, "event.task-submitted.json")
	dec := decoderFor(t, ex.schema)
	long := "1." + strings.Repeat("0", 31) // 33 bytes
	data := encodeJSON(ex.instance, "", func(p string, _ any) ([]byte, bool) {
		if p == "/seq" {
			return []byte(long), true
		}
		return nil, false
	})
	expectReject(t, dec, data, "a 33-byte number literal at /seq")
}

// TestMessageSizeCap: inputs above 1 MiB are rejected, at exactly 1 MiB accepted; DecodeWithLimit can lower the
// cap and never raise it; a limit ≤ 0 means the default.
// INV-4
func TestMessageSizeCap(t *testing.T) {
	if decode.DefaultMaxMessageBytes != 1<<20 {
		t.Fatalf("decode.DefaultMaxMessageBytes = %d, want %d", decode.DefaultMaxMessageBytes, 1<<20)
	}
	d := oneValidDocument(t)
	body := mustMarshal(t, d.instance)
	pad := func(n int) []byte {
		return append(append([]byte{}, body...), bytes.Repeat([]byte{' '}, n-len(body))...)
	}
	atCap, overCap := pad(1<<20), pad(1<<20+1)
	dec := decoderFor(t, d.schema)
	if _, err := dec(atCap); err != nil {
		t.Errorf("Decoders rejects a valid document of exactly 1 MiB: %v", err)
	}
	expectReject(t, dec, overCap, "1 MiB + 1 byte through Decoders")
	limited := func(maxBytes int) func([]byte) (any, error) {
		return func(b []byte) (any, error) { return decode.DecodeWithLimit(d.schema, b, maxBytes) }
	}
	expectReject(t, limited(4<<20), overCap, "1 MiB + 1 byte with DecodeWithLimit(4 MiB): the cap cannot be raised")
	expectReject(t, limited(0), overCap, "1 MiB + 1 byte with DecodeWithLimit(0)")
	expectReject(t, limited(-1), overCap, "1 MiB + 1 byte with DecodeWithLimit(-1)")
	if _, err := decode.DecodeWithLimit(d.schema, atCap, 0); err != nil {
		t.Errorf("DecodeWithLimit(0) rejects 1 MiB: %v (0 means the default)", err)
	}
	if _, err := decode.DecodeWithLimit(d.schema, body, len(body)); err != nil {
		t.Errorf("DecodeWithLimit(len) rejects its input: %v", err)
	}
	expectReject(t, limited(len(body)-1), body, "an input one byte over a lowered limit")
	expectReject(t, func(b []byte) (any, error) { return decode.DecodeWithLimit("faro/no-such.v1", b, 0) }, body, "an unknown registry key")
}

// TestErrorMessagesAreBounded: errors stay at most 256 bytes when the input carries a 100 KB member name, a 100 KB
// string value, or thousands of violations.
// INV-4
func TestErrorMessagesAreBounded(t *testing.T) {
	d := oneValidDocument(t)
	dec := decoderFor(t, d.schema)
	big := strings.Repeat("x", 100_000)
	doc := deepCopy(d.instance)
	object(doc)[big] = 1
	expectReject(t, dec, mustMarshal(t, doc), "a 100 KB unknown member name")
	doc = deepCopy(d.instance)
	if _, err := setPointer(doc, "/priority_class", big); err != nil {
		t.Fatal(err)
	}
	expectReject(t, dec, mustMarshal(t, doc), "a 100 KB string value at an enum member")
	doc = deepCopy(d.instance)
	for i := range 5000 {
		object(doc)["x_unknown_"+strconv.Itoa(i)] = i
	}
	expectReject(t, dec, mustMarshal(t, doc), "5000 unknown members")
}
