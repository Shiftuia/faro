package decode

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestFormats(t *testing.T) {
	t.Run("uuid", func(t *testing.T) {
		for _, ok := range []string{
			"0193a1b2-c3d4-7e5f-8a9b-000000000400",
			"550e8400-e29b-41d4-a716-446655440000",
		} {
			if !isUUID(ok) {
				t.Errorf("isUUID(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{
			"",
			"550E8400-e29b-41d4-a716-446655440000",
			"0193a1b2-c3d4-7e5f-8a9b-00000000040z",
			"0193a1b2c3d4-7e5f-8a9b-000000000400-",
		} {
			if isUUID(bad) {
				t.Errorf("isUUID(%q) = true, want false", bad)
			}
		}
	})

	t.Run("uuidv7", func(t *testing.T) {
		if !isUUIDv7("0193a1b2-c3d4-7e5f-8a9b-000000000400") {
			t.Error("valid uuidv7 rejected")
		}
		for _, bad := range []string{
			"0193a1b2-c3d4-4e5f-8a9b-000000000400", // version 4
			"0193a1b2-c3d4-7e5f-ca9b-000000000400", // variant c
			"0193A1B2-C3D4-7E5F-8A9B-000000000400", // uppercase
		} {
			if isUUIDv7(bad) {
				t.Errorf("isUUIDv7(%q) = true, want false", bad)
			}
		}
	})

	t.Run("date-time", func(t *testing.T) {
		for _, ok := range []string{
			"0001-01-01T00:00:00Z",
			"2026-11-26T10:00:00Z",
			"2026-11-26T10:00:00.123Z",
			"2026-11-26T10:00:00.123456789Z",
			"9999-12-31T23:59:59Z",
		} {
			if !isDateTime(ok) {
				t.Errorf("isDateTime(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{
			"0000-01-01T00:00:00Z",
			"0000-12-31T23:59:59Z",
			"2026-11-26T10:00:00+00:00",
			"2026-11-26T10:00:00-05:00",
			"2026-11-26t10:00:00Z",
			"2026-11-26T10:00:00z",
			"2026-11-26 10:00:00Z",
			"2026-11-26T10:00:00.",
			"2026-11-26T10:00:00.Z",
			"2026-11-26T10:00:00.1234567890Z",
			"2026-02-29T10:00:00Z",
			"2026-11-26T23:59:60Z",
		} {
			if isDateTime(bad) {
				t.Errorf("isDateTime(%q) = true, want false", bad)
			}
		}
	})

	t.Run("hostname", func(t *testing.T) {
		for _, ok := range []string{"thinkcentre", "host-01.lan", "a"} {
			if !isHostname(ok) {
				t.Errorf("isHostname(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{"", "-host", "host-", "host_name", "Host", "a..b", strings.Repeat("a", 64)} {
			if isHostname(bad) {
				t.Errorf("isHostname(%q) = true, want false", bad)
			}
		}
	})

	t.Run("uri", func(t *testing.T) {
		for _, ok := range []string{
			"unix:///run/user/1000/hostres/broker.sock",
			"http://127.0.0.1:8740",
			"https://[::1]:8443/v1?a=1#frag",
			"http://[v7.fe80::a]/x",
			"unix:///tmp/a%20b",
		} {
			if !isURI(ok) {
				t.Errorf("isURI(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{
			"",
			"relative/path",
			"unix:///tmp/a b",
			"unix:///tmp/%2",
			"unix:///tmp/%ZZ",
			"http://h:abc/x",
			"http://[::1/x",
			"http://[face]/x",
			"http://[:::]/x",
		} {
			if isURI(bad) {
				t.Errorf("isURI(%q) = true, want false", bad)
			}
		}
	})

	t.Run("faro-endpoint", func(t *testing.T) {
		for _, ok := range []string{
			"unix:///run/user/1000/hostres/hostres.sock",
			"http://127.0.0.1:8740",
			"http://localhost:8740",
			"http://[::1]:8740",
		} {
			if !isFaroEndpoint(ok) {
				t.Errorf("isFaroEndpoint(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{
			"",
			"ftp://host/path",
			"unix:relative",
			"unix:///",
			"unix://host/path",
			"unix:///run/sock?x=1",
			"relative/path",
			"https://127.0.0.1:8740",
			"http://127.0.0.1",
			"http://127.0.0.1:0",
			"http://127.0.0.1:65536",
			"http://127.0.0.1:8740/v1",
			"http://user@127.0.0.1:8740",
			"http://:8740",
		} {
			if isFaroEndpoint(bad) {
				t.Errorf("isFaroEndpoint(%q) = true, want false", bad)
			}
		}
	})
}

func TestExactInt64AndIntegralSpellings(t *testing.T) {
	// R-1 & R-2 regressions: preserve >2^53 exact int64 and accept integral spellings like 60.0 / 6e1.
	const bigSeq = "9007199254740993"
	in := `{"schema":"faro.api.v1.accepted","event_id":"0193a1b2-c3d4-7e5f-8a9b-000000000400","seq":` + bigSeq + `,"replayed":false}`
	v, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(in))
	if err != nil {
		t.Fatalf("Decode big int64: %v", err)
	}
	acc, ok := v.(*contract.Accepted)
	if !ok {
		t.Fatalf("got %T, want *contract.Accepted", v)
	}
	if int64(acc.Seq) != 9007199254740993 {
		t.Errorf("Seq = %d, want 9007199254740993", acc.Seq)
	}
	raw, err := json.Marshal(acc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), bigSeq) {
		t.Errorf("marshaled JSON lost precision: %s", raw)
	}

	for _, spelling := range []string{"60.0", "6e1", "600e-1", "6.0E+1"} {
		body := `{"schema":"faro.api.v1.accepted","event_id":"0193a1b2-c3d4-7e5f-8a9b-000000000400","seq":` + spelling + `,"replayed":true}`
		got, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(body))
		if err != nil {
			t.Errorf("spelling %s rejected: %v", spelling, err)
			continue
		}
		if got.(*contract.Accepted).Seq != 60 {
			t.Errorf("spelling %s decoded as %d, want 60", spelling, got.(*contract.Accepted).Seq)
		}
	}
}

func TestExactDecimalModel(t *testing.T) {
	for _, tc := range []struct {
		lit, unmarshaled string
	}{
		{"0", "0"},
		{"-0", "0"},
		{"-0.000e+2", "0"},
		{"0.1", "0.1"},
		{"9007199254740993", "9007199254740993"},
		{"1e400", "1e400"},
		{"1.25e-10", "1.25e-10"},
	} {
		d := contract.Decimal(tc.lit)
		raw, err := json.Marshal(d)
		if err != nil {
			t.Errorf("Marshal(%q) failed: %v", tc.lit, err)
			continue
		}
		if string(raw) != tc.lit {
			t.Errorf("Marshal(%q) = %s, want %s", tc.lit, raw, tc.lit)
		}
		// R2-6 + step 3k: UnmarshalJSON preserves exact literal and canonicalises signed zero to "0".
		var got contract.Decimal
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Errorf("Unmarshal(%s) failed: %v", raw, err)
			continue
		}
		if got != contract.Decimal(tc.unmarshaled) {
			t.Errorf("Unmarshal(%s) = %q, want %q", raw, got, tc.unmarshaled)
		}
	}
	// Whitespace-padded direct UnmarshalJSON call preserves trimmed literal.
	var padded contract.Decimal
	if err := padded.UnmarshalJSON([]byte(" \t\n9007199254740993\r ")); err != nil || padded != "9007199254740993" {
		t.Errorf("UnmarshalJSON padded = (%q, %v), want (9007199254740993, nil)", padded, err)
	}
	// Nullable *Decimal in struct handles explicit null and exact literals via encoding/json.
	type box struct {
		Cost *contract.Decimal `json:"cost"`
	}
	var bNull box
	initVal := contract.Decimal("1.5")
	bNull.Cost = &initVal
	if err := json.Unmarshal([]byte(`{"cost":null}`), &bNull); err != nil {
		t.Fatalf("Unmarshal nullable null failed: %v", err)
	}
	if bNull.Cost != nil {
		t.Errorf("Unmarshal nullable null left non-nil %q", *bNull.Cost)
	}
	var bBig box
	if err := json.Unmarshal([]byte(`{"cost":1e400}`), &bBig); err != nil {
		t.Fatalf("Unmarshal nullable 1e400 failed: %v", err)
	}
	if bBig.Cost == nil || *bBig.Cost != "1e400" {
		t.Errorf("Unmarshal nullable 1e400 = %v, want 1e400", bBig.Cost)
	}
	// Reject invalid literals on both MarshalJSON and UnmarshalJSON.
	for _, bad := range []string{"", "abc", "01", "1.", ".5", "1e", "1e+", "-"} {
		if _, err := json.Marshal(contract.Decimal(bad)); err == nil {
			t.Errorf("Marshal(%q) succeeded, want error", bad)
		}
		var d contract.Decimal
		if err := d.UnmarshalJSON([]byte(bad)); err == nil {
			t.Errorf("UnmarshalJSON(%q) succeeded, want error", bad)
		}
	}
	for _, badJSON := range []string{`"123"`, `true`, `null`, `{}`, `[]`} {
		var d contract.Decimal
		if err := json.Unmarshal([]byte(badJSON), &d); err == nil {
			t.Errorf("json.Unmarshal(%s) into Decimal succeeded, want error", badJSON)
		}
	}
	var nilPtr *contract.Decimal
	if err := nilPtr.UnmarshalJSON([]byte("1")); err == nil {
		t.Error("UnmarshalJSON on nil *Decimal succeeded, want error")
	}
}

func TestSchemaDocumentsDefensiveCopy(t *testing.T) {
	// R2-1: SchemaDocuments returns deep copies so caller mutation cannot affect subsequent calls.
	docs1 := SchemaDocuments()
	common1, ok := docs1["common.v1.json"].(map[string]any)
	if !ok {
		t.Fatal("SchemaDocuments missing common.v1.json")
	}
	defs1 := common1["$defs"].(map[string]any)
	ep1 := defs1["endpoint"].(map[string]any)
	if ep1["format"] != "faro-endpoint" {
		t.Fatalf("common.v1.json#/$defs/endpoint format = %v, want faro-endpoint", ep1["format"])
	}
	ep1["format"] = "mutated"

	docs2 := SchemaDocuments()
	ep2 := docs2["common.v1.json"].(map[string]any)["$defs"].(map[string]any)["endpoint"].(map[string]any)
	if ep2["format"] != "faro-endpoint" {
		t.Errorf("SchemaDocuments leaked mutation: got %v, want faro-endpoint", ep2["format"])
	}
}

func TestTruncationNeverSplitsEscapes(t *testing.T) {
	// R2-10: truncating escaped segments must never split \xNN, \uNNNN, \UNNNNNNNN, \n, \\, \", or UTF-8 runes.
	samples := []string{
		strings.Repeat("\x00", 64),
		"a" + strings.Repeat("\x00", 64),
		"ab" + strings.Repeat("\x00", 64),
		"abc" + strings.Repeat("\x00", 64),
		strings.Repeat("\n", 64),
		"a" + strings.Repeat("\n", 64),
		strings.Repeat(`\`, 64),
		"a" + strings.Repeat(`\`, 64),
		strings.Repeat(`"`, 64),
		"a" + strings.Repeat(`"`, 64),
		strings.Repeat("\u202e", 32),
		"a" + strings.Repeat("\u202e", 32),
		strings.Repeat("\U00010000", 16),
		"abc" + strings.Repeat("\U00010000", 16),
		strings.Repeat("€", 40),
		strings.Repeat(`\`+"\x00", 32),
	}
	for _, s := range samples {
		q := quoteErrorSegment(s)
		if len(q) > maxErrorValueBytes {
			t.Errorf("quoteErrorSegment len = %d > %d: %s", len(q), maxErrorValueBytes, q)
		}
		if _, err := strconv.Unquote(q); err != nil {
			t.Errorf("quoteErrorSegment produced broken escape sequence %s: %v", q, err)
		}
		e := escapeErrorSegment(s)
		if len(e) > maxErrorValueBytes {
			t.Errorf("escapeErrorSegment len = %d > %d: %s", len(e), maxErrorValueBytes, e)
		}
		if _, err := strconv.Unquote(`"` + e + `"`); err != nil {
			t.Errorf("escapeErrorSegment produced broken escape sequence %q: %v", e, err)
		}
	}
	// Direct boundError truncation at 256 bytes must also keep escape sequences intact.
	longEsc := `prefix: "` + strings.Repeat(`\x00`, 80) + `"`
	capped := truncateBytes(longEsc, maxErrorTotalBytes)
	if len(capped) > maxErrorTotalBytes {
		t.Errorf("truncateBytes len = %d > %d", len(capped), maxErrorTotalBytes)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(capped, `prefix: "`), "...")
	if _, err := strconv.Unquote(`"` + body + `"`); err != nil {
		t.Errorf("truncateBytes split escape in total error message %q: %v", capped, err)
	}
}

func TestReaderCapAndTrailingControlByte(t *testing.T) {
	in := []byte(`{"schema":"faro.api.v1.accepted","event_id":"0193a1b2-c3d4-7e5f-8a9b-000000000400","seq":1,"replayed":false}`)
	if _, err := DecodeReader("faro/api-write.v1#/$defs/accepted", bytes.NewReader(in)); err != nil {
		t.Fatalf("DecodeReader valid: %v", err)
	}
	if _, err := DecodeReaderWithLimit("faro/api-write.v1#/$defs/accepted", bytes.NewReader(in), len(in)-1); err == nil {
		t.Error("DecodeReaderWithLimit accepted input over lowered cap")
	}
	if _, err := DecodeReader("faro/api-write.v1#/$defs/accepted", nil); err == nil {
		t.Error("DecodeReader accepted nil reader")
	}
	// R-8: vertical tab trailing byte must be rejected.
	if _, err := Decode("faro/api-write.v1#/$defs/accepted", append(bytes.Clone(in), 0x0b)); err == nil {
		t.Error("accepted trailing 0x0b byte")
	}
}

func loadConfigExample(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "config.example.json"))
	if err != nil {
		t.Fatalf("read config.example.json: %v", err)
	}
	var wrap struct {
		Instance map[string]any `json:"instance"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&wrap); err != nil {
		t.Fatalf("parse config.example.json: %v", err)
	}
	return wrap.Instance
}

func TestErrorBoundsAndUnwrap(t *testing.T) {
	// R1-11 segment bound: duplicate key of 64 escaped NUL bytes must escape first and cap
	// the displayed quoted segment at 64 bytes, while keeping total error <= 256 bytes.
	nulKey := strings.Repeat(`\u0000`, 64)
	dup := `{"` + nulKey + `":1,"` + nulKey + `":2}`
	_, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(dup))
	if err == nil {
		t.Fatal("accepted duplicate escaped NUL key")
	}
	msg := err.Error()
	if strings.ContainsAny(msg, "\x00\n\r") {
		t.Errorf("duplicate key error contains unescaped control byte: %q", msg)
	}
	const dupPrefix = "duplicate member name "
	if !strings.HasPrefix(msg, dupPrefix) {
		t.Fatalf("unexpected duplicate key error format: %q", msg)
	}
	seg := strings.TrimPrefix(msg, dupPrefix)
	if len(seg) > maxErrorValueBytes {
		t.Errorf("displayed duplicate key segment len = %d > %d: %s", len(seg), maxErrorValueBytes, seg)
	}
	if len(msg) > maxErrorTotalBytes {
		t.Errorf("duplicate key error len = %d > %d: %s", len(msg), maxErrorTotalBytes, msg)
	}

	// R1-11 validation path bound: a config role name with literal newlines and >64 bytes
	// must be escaped first (no raw newline), capped at 64 bytes per segment, and total <= 256 bytes.
	cfg := loadConfigExample(t)
	roles := cfg["roles"].(map[string]any)
	badRole := "bad\nrole\r" + strings.Repeat("x", 50)
	roles[badRole] = map[string]any{} // invalid role_bridge to trigger validation error under /roles/<badRole>
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Decode("faro/config.v1", cfgBytes)
	if err == nil {
		t.Fatal("accepted invalid config role")
	}
	vmsg := err.Error()
	if strings.ContainsAny(vmsg, "\n\r") {
		t.Errorf("validation error contains literal newline: %q", vmsg)
	}
	if len(vmsg) > maxErrorTotalBytes {
		t.Errorf("validation error len = %d > %d", len(vmsg), maxErrorTotalBytes)
	}
	if _, rest, ok := strings.Cut(vmsg, "/roles/"); ok {
		roleSeg, _, _ := strings.Cut(rest, " ")
		roleSeg, _, _ = strings.Cut(roleSeg, "/")
		if len(roleSeg) > maxErrorValueBytes {
			t.Errorf("validation path segment len = %d > %d: %q", len(roleSeg), maxErrorValueBytes, roleSeg)
		}
	} else {
		t.Errorf("expected /roles/ in validation error, got %q", vmsg)
	}

	// Total error cap tested separately via a multi-segment path > 256 bytes.
	longLoc := []string{
		strings.Repeat("a", 80),
		strings.Repeat("b", 80),
		strings.Repeat("c", 80),
		strings.Repeat("d", 80),
		strings.Repeat("e", 80),
	}
	if ptr := formatInstanceLocation(longLoc); len(ptr) <= maxErrorTotalBytes {
		t.Fatalf("test setup: expected multi-segment pointer > %d bytes, got %d", maxErrorTotalBytes, len(ptr))
	}
	capped := boundError(errors.New("prefix: " + formatInstanceLocation(longLoc)))
	if len(capped.Error()) > maxErrorTotalBytes {
		t.Errorf("boundError len = %d > %d", len(capped.Error()), maxErrorTotalBytes)
	}

	// Schema validation errors wrap *jsonschema.ValidationError.
	_, err = Decode("faro/api-write.v1#/$defs/accepted", []byte(`{}`))
	if err == nil {
		t.Fatal("accepted empty accepted object")
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		t.Errorf("error %T does not unwrap to *jsonschema.ValidationError", err)
	}
	if len(err.Error()) > maxErrorTotalBytes {
		t.Errorf("validation error len = %d > %d", len(err.Error()), maxErrorTotalBytes)
	}
}

func TestConcurrentDecode(t *testing.T) {
	in := []byte(`{"schema":"faro.api.v1.accepted","event_id":"0193a1b2-c3d4-7e5f-8a9b-000000000400","seq":42,"replayed":false}`)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if _, err := Decode("faro/api-write.v1#/$defs/accepted", in); err != nil {
					t.Errorf("concurrent Decode failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestDefaultsAndLimitsAndHostresLeaseRequest(t *testing.T) {
	// Schema default: task-spec.v1 reject_if_paused defaults to false when absent.
	ts := `{"schema":"faro.task-spec.v1","idempotency_key":"k1","title":"t","brief_md":"b","work_type":"research","acceptance":[{"n":1,"text":"ok"}],"repos":[],"priority_class":"p2","tier":"M"}`
	v, err := Decode("faro/task-spec.v1", []byte(ts))
	if err != nil {
		t.Fatalf("Decode task-spec without reject_if_paused: %v", err)
	}
	spec := v.(*contract.TaskSpec)
	if spec.RejectIfPaused {
		t.Errorf("RejectIfPaused = true, want default false")
	}

	// Nonzero schema default (R1-14): config.v1 hostres.session_ttl_s defaults to 300 when omitted.
	cfgMap := loadConfigExample(t)
	hostresMap := cfgMap["hostres"].(map[string]any)
	delete(hostresMap, "session_ttl_s")
	cfgData, err := json.Marshal(cfgMap)
	if err != nil {
		t.Fatal(err)
	}
	cfgVal, err := Decode("faro/config.v1", cfgData)
	if err != nil {
		t.Fatalf("Decode config without session_ttl_s: %v", err)
	}
	cfg := cfgVal.(*contract.Config)
	if cfg.Hostres.SessionTtlS != 300 {
		t.Errorf("Hostres.SessionTtlS = %d, want default 300", cfg.Hostres.SessionTtlS)
	}

	// Faro endpoint forms through config decoder (R1-4).
	for _, badEndpoint := range []string{"ftp://host/path", "unix:relative"} {
		badCfg := loadConfigExample(t)
		badCfg["hostres"].(map[string]any)["endpoint"] = badEndpoint
		raw, _ := json.Marshal(badCfg)
		if _, err := Decode("faro/config.v1", raw); err == nil {
			t.Errorf("config decoder accepted invalid endpoint %q", badEndpoint)
		}
	}

	// Hostres lease request (R1-3): explicit wait_timeout_s: null required, marshaled explicitly,
	// and omission or integer rejected.
	const explicitNullBody = `{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none","wait_timeout_s":null}`
	lr, err := Decode("faro/common.v1#/$defs/hostres_lease_request", []byte(explicitNullBody))
	if err != nil {
		t.Fatalf("hostres_lease_request rejected valid %s: %v", explicitNullBody, err)
	}
	out, err := json.Marshal(lr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"wait_timeout_s":null`) {
		t.Errorf("marshaled hostres_lease_request omitted explicit null wait_timeout_s: %s", out)
	}
	if _, err := Decode("faro/common.v1#/$defs/hostres_lease_request", out); err != nil {
		t.Errorf("hostres_lease_request rejected its own marshaled output %s: %v", out, err)
	}
	for _, bad := range []string{
		`{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none"}`,
		`{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none","wait_timeout_s":0}`,
	} {
		if _, err := Decode("faro/common.v1#/$defs/hostres_lease_request", []byte(bad)); err == nil {
			t.Errorf("hostres_lease_request accepted invalid %s", bad)
		}
	}

	// Deep nesting rejected.
	deep := strings.Repeat(`{"a":`, maxJSONDepth+2) + `1` + strings.Repeat(`}`, maxJSONDepth+2)
	if _, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(deep)); err == nil {
		t.Error("accepted JSON exceeding maxJSONDepth")
	}

	// Extreme exponent rejected.
	bigExp := `{"schema":"faro.api.v1.accepted","event_id":"0193a1b2-c3d4-7e5f-8a9b-000000000400","seq":1e1001,"replayed":false}`
	if _, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(bigExp)); err == nil {
		t.Error("accepted extreme exponent 1e1001")
	}

	// Explicit nil interface on error (R-10).
	got, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(`{}`))
	if err == nil || got != nil {
		t.Errorf("want (nil, err), got (%T, %v)", got, err)
	}
}

func TestValidationErrorOrderIsDeterministic(t *testing.T) {
	// R3-16: multiple independent errors must always report the lexicographically smallest (instance path, keyword).
	bad := []byte(`{"schema":"faro.api.v1.accepted","event_id":"not-a-uuid","seq":0,"replayed":"nope"}`)
	var first string
	for i := range 50 {
		_, err := Decode("faro/api-write.v1#/$defs/accepted", bad)
		if err == nil {
			t.Fatal("accepted invalid accepted payload")
		}
		if i == 0 {
			first = err.Error()
			continue
		}
		if err.Error() != first {
			t.Fatalf("attempt %d: got %q, want %q", i, err.Error(), first)
		}
	}
	if !strings.Contains(first, "/event_id") {
		t.Errorf("expected smallest pointer /event_id, got %q", first)
	}
}
