package acceptance_test

// Amendment 1c: the decode-level findings of docs/archive/reviews/0005-f3-step1-code-review.md that need a test.
// Every row was checked against the schemas: each value accepted here is schema-valid, each rejected one is not, or
// (R1-3, R1-4, R1-14 defaults) the expected schema state is stated in the test.

import (
	"strings"
	"testing"
)

// mutateAndDecode sets ptr of an example to raw JSON and decodes it with the example's decoder.
func mutateAndDecode(t *testing.T, file, ptr, raw string) (in any, out any, err error) {
	t.Helper()
	ex := exampleNamed(t, file)
	doc := deepCopy(ex.instance)
	if _, err := getPointer(doc, ptr); err != nil {
		t.Fatalf("%s#%s: %v", file, ptr, err)
	}
	if _, err := setPointer(doc, ptr, mustParseJSON(t, "value", []byte(raw))); err != nil {
		t.Fatal(err)
	}
	data := encodeJSON(doc, "", nil) // keeps the literal spelling of numbers
	v, err := decoderFor(t, ex.schema)(data)
	if err != nil {
		return doc, nil, err
	}
	return doc, mustParseJSON(t, "output", mustMarshal(t, v)), nil
}

// exactRoundTrips are schema-valid numbers that must survive decode and re-encode with their exact value.
var exactRoundTrips = []struct{ file, ptr, value, why string }{
	// R1-1: cost_usd is `number, minimum 0`. 2^53+1 is not a float64; a float64 field rounds it to 2^53.
	{"stage-run.research.json", "/usage/cost_usd", `9007199254740993`, "R1-1: 2^53+1 kept exactly"},
	{"stage-run.research.json", "/invocations/0/usage/cost_usd", `9007199254740993`, "R1-1: 2^53+1 kept exactly (invocation usage)"},
	// R1-1: 1e400 is schema-valid (no maximum on a number) and within the 32-byte literal fence. Chosen behaviour:
	// preserved exactly, not rejected. The decoder must accept exactly what the schema accepts (one representation,
	// no schema drift: hostres ADR-0003 §2–§3); a bound on costs would be a schema `maximum`, not a decoder rule.
	{"stage-run.research.json", "/usage/cost_usd", `1e400`, "R1-1: 1e400 preserved exactly"},
	{"stage-run.research.json", "/usage/cost_usd", `0.1`, "decimal fraction kept exactly"},
	// R1-2: exit_code is a signed int64; the minimum is schema-valid once its lower bound is declared.
	{"stage-run.research.json", "/invocations/0/exit_code", `-9223372036854775808`, "R1-2: int64 min (invocation)"},
	{"event.stage-run-ended-failed-limit.json", "/payload/failure/exit_code", `-9223372036854775808`, "R1-2: int64 min (failure)"},
	{"event.stage-run-ended-failed-limit.json", "/payload/invocations/0/exit_code", `-9223372036854775808`, "R1-2: int64 min (event invocation)"},
	{"stage-run.research.json", "/invocations/0/exit_code", `9223372036854775807`, "int64 max"},
}

// TestNumbersRoundTripExactly: each row decodes and re-encodes to the same exact decimal (jsonDiff compares numbers
// as exact rationals). Spec: review 0005 R1-1, R1-2; brief f3-01a ("one representation"); NFR-4.
func TestNumbersRoundTripExactly(t *testing.T) {
	defaults := schemaDefaults(t)
	for _, row := range exactRoundTrips {
		t.Run(row.file+"#"+row.ptr+" "+row.value, func(t *testing.T) {
			in, out, err := mutateAndDecode(t, row.file, row.ptr, row.value)
			if err != nil {
				t.Fatalf("rejected a schema-valid %s at %s (%s): %v", row.value, row.ptr, row.why, err)
			}
			want, _ := getPointer(in, row.ptr)
			got, err := getPointer(out, row.ptr)
			if err != nil {
				t.Fatalf("output lost %s: %v", row.ptr, err)
			}
			if d := jsonDiff(row.ptr, want, got, nil); d != "" {
				t.Errorf("%s: %s (%s)", row.value, d, row.why)
			}
			if d := jsonDiff("", in, out, defaults); d != "" {
				t.Errorf("document does not round-trip: %s", d)
			}
		})
	}
}

// signedRangeRejects are just outside int64: rejected by the schema once exit_code declares its minimum (R1-2), and
// in any case not representable.
var signedRangeRejects = []struct{ file, ptr, value string }{
	{"stage-run.research.json", "/invocations/0/exit_code", `-9223372036854775809`},
	{"event.stage-run-ended-failed-limit.json", "/payload/failure/exit_code", `-9223372036854775809`},
	{"event.stage-run-ended-failed-limit.json", "/payload/invocations/0/exit_code", `-9223372036854775809`},
	{"stage-run.research.json", "/invocations/0/exit_code", `9223372036854775808`},
}

// TestExitCodeSignedRange: one below int64 min (and one above max) is rejected, and every exit_code in faro's schemas
// declares minimum −2^63 and maximum 2^63−1. Spec: review 0005 R1-2; NFR-4.
func TestExitCodeSignedRange(t *testing.T) {
	for _, row := range signedRangeRejects {
		if _, _, err := mutateAndDecode(t, row.file, row.ptr, row.value); err == nil {
			t.Errorf("%s#%s accepts %s (outside int64)", row.file, row.ptr, row.value)
		}
	}
	n := 0
	for name, doc := range loadSchemas(t) {
		walkSchema(doc, "", func(ptr, key string, value any) {
			if key != "properties" {
				return
			}
			node := object(object(value)["exit_code"])
			if node == nil {
				return
			}
			var ints []map[string]any
			if hasType(node, "integer") {
				ints = append(ints, node)
			}
			if list, ok := node["anyOf"].([]any); ok {
				for _, b := range list {
					if m := object(b); m != nil && hasType(m, "integer") {
						ints = append(ints, m)
					}
				}
			}
			for _, m := range ints {
				n++
				mn, okMin := intValue(m["minimum"])
				mx, okMax := intValue(m["maximum"])
				if !okMin || mn.String() != "-9223372036854775808" || !okMax || mx.String() != "9223372036854775807" {
					t.Errorf("%s%s/exit_code: want minimum -9223372036854775808 and maximum 9223372036854775807, got %v and %v",
						name, ptr, m["minimum"], m["maximum"])
				}
			}
		})
	}
	if n < 2 {
		t.Errorf("found %d exit_code integer nodes, want at least 2 (common.v1 invocation, event.v1 failure)", n)
	}
}

// TestEndpointForms: config.hostres.endpoint accepts the two documented forms (`unix:///abs/path`,
// `http://host:port`) and rejects other schemes and relative forms. The generic RFC 3986 `uri` check accepts
// ftp://host/path and unix:relative; the deleted validator rejected both, so faro's endpoint needs its own check.
// Spec: review 0005 R1-4; common.v1 $defs/endpoint; validate_contracts.py check 3 (uri).
func TestEndpointForms(t *testing.T) {
	for _, v := range []string{`"unix:///run/user/1000/hostres/hostres.sock"`, `"http://127.0.0.1:8740"`} {
		if _, _, err := mutateAndDecode(t, "config.example.json", "/hostres/endpoint", v); err != nil {
			t.Errorf("endpoint %s rejected: %v", v, err)
		}
	}
	for _, v := range []string{`"ftp://host/path"`, `"unix:relative"`, `"relative/path"`} {
		if _, _, err := mutateAndDecode(t, "config.example.json", "/hostres/endpoint", v); err == nil {
			t.Errorf("endpoint %s accepted (only unix:///abs/path and http://host:port)", v)
		}
	}
}

// TestDateTimeYearBounds: RFC 3339 years run from 0001; year 0000 is rejected (as the deleted Python checker did;
// Go's time.Parse accepts it), 0001 and 9999 are accepted. Spec: review 0005 R1-14; validate_contracts.py check 3.
func TestDateTimeYearBounds(t *testing.T) {
	for v, accept := range map[string]bool{
		`"0000-01-01T00:00:00Z"`: false,
		`"0000-12-31T23:59:59Z"`: false,
		`"0001-01-01T00:00:00Z"`: true,
		`"9999-12-31T23:59:59Z"`: true,
	} {
		_, _, err := mutateAndDecode(t, "event.task-submitted.json", "/ts", v)
		switch {
		case accept && err != nil:
			t.Errorf("ts %s rejected: %v", v, err)
		case !accept && err == nil:
			t.Errorf("ts %s accepted (year 0000 is outside RFC 3339)", v)
		}
	}
}

// TestNoDefaultOnARequiredProperty: a `default` on a required property can never apply, so none exists; the only
// nonzero default, config.v1 hostres.session_ttl_s (300), therefore belongs to an optional property.
// Spec: review 0005 R1-14 (a nonzero default on an omitted optional property); FR-75 (config defaults).
func TestNoDefaultOnARequiredProperty(t *testing.T) {
	for name, doc := range loadSchemas(t) {
		walkSchema(doc, "", func(ptr, key string, value any) {
			if key != "properties" {
				return
			}
			parent, _ := getPointer(doc, ptr)
			req, _ := stringList(dig(parent, "required"))
			for prop, schema := range object(value) {
				if _, has := object(schema)["default"]; has && strings.Contains(","+strings.Join(req, ",")+",", ","+prop+",") {
					t.Errorf("%s%s/properties/%s: default on a required property (dead default)", name, ptr, prop)
				}
			}
		})
	}
}

// TestDefaultAppliedToOmittedOptional: omitting config hostres.session_ttl_s (default 300) decodes, and the decoded
// value carries 300. A decoder that does not apply defaults yields 0 (or omits it) and fails, unlike a `false`
// default. Spec: review 0005 R1-14; hostres ADR-0003 §3 (defaults applied after validation).
func TestDefaultAppliedToOmittedOptional(t *testing.T) {
	ex := exampleNamed(t, "config.example.json")
	doc := deepCopy(ex.instance)
	delete(object(dig(doc, "hostres")), "session_ttl_s")
	v, err := decoderFor(t, ex.schema)(mustMarshal(t, doc))
	if err != nil {
		t.Fatalf("config without hostres.session_ttl_s rejected (it must be optional with default 300): %v", err)
	}
	got := dig(mustParseJSON(t, "output", mustMarshal(t, v)), "hostres", "session_ttl_s")
	if jsonDiff("", got, mustParseJSON(t, "300", []byte("300")), nil) != "" {
		t.Errorf("decoded hostres.session_ttl_s = %v, want the schema default 300", got)
	}
}

// TestLeaseRequestKeepsExplicitNull: faro sends `wait_timeout_s: null` explicitly (ADR-0001 §9). The narrowed schema
// requires the member; the decoder rejects its omission; and re-encoding every lease request of every valid document
// emits the member as an explicit null. Expected to fail until hostres step 3k fixes the generated `omitzero` tag of
// lease-request `wait_timeout_s` and faro re-pins. Spec: review 0005 R1-3; contracts/README.md (sent).
func TestLeaseRequestKeepsExplicitNull(t *testing.T) {
	req, _ := stringList(dig(loadSchemas(t)["common.v1.json"], "$defs", "hostres_lease_request", "required"))
	if !strings.Contains(","+strings.Join(req, ",")+",", ",wait_timeout_s,") {
		t.Errorf("common.v1 hostres_lease_request required = %v; want wait_timeout_s required (explicit null)", req)
	}
	ex := exampleNamed(t, "hostres.lease-request.agent.json")
	dec := decoderFor(t, ex.schema)
	omitted := object(deepCopy(ex.instance))
	delete(omitted, "wait_timeout_s")
	if _, err := dec(mustMarshal(t, omitted)); err == nil {
		t.Error("a lease request without wait_timeout_s is accepted")
	}
	n := 0
	for _, d := range validDocuments(t) {
		v, err := decoderFor(t, d.schema)(mustMarshal(t, d.instance))
		if err != nil {
			continue // reported by TestValidDocumentsDecodeAndRoundTrip
		}
		out := mustParseJSON(t, "output", mustMarshal(t, v))
		check := func(ptr string, in any) {
			if _, ok := object(in)["wait_timeout_s"]; !ok {
				return
			}
			n++
			o, err := getPointer(out, ptr)
			if err != nil {
				t.Errorf("%s: output lost the lease request at %s", d.id, ptrOrRoot(ptr))
				return
			}
			if w, ok := object(o)["wait_timeout_s"]; !ok || w != nil {
				t.Errorf("%s: re-encoded lease request at %s has wait_timeout_s %v (present %v); want an explicit null", d.id, ptrOrRoot(ptr), w, ok)
			}
		}
		if d.schema == "faro/common.v1#/$defs/hostres_lease_request" {
			check("", d.instance)
		}
		var ptrs []string
		objectPointers(d.instance, "", &ptrs)
		for _, p := range ptrs {
			if lastPart(p) == "lease_request" {
				o, _ := getPointer(d.instance, p)
				check(p, o)
			}
		}
	}
	if n < 3 {
		t.Errorf("only %d lease requests with wait_timeout_s found", n)
	}
}
