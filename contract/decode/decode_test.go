package decode

import (
	"bytes"
	"encoding/json"
	"errors"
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
			"2026-11-26T10:00:00Z",
			"2026-11-26T10:00:00.123Z",
			"2026-11-26T10:00:00.1234567890Z",
		} {
			if !isDateTime(ok) {
				t.Errorf("isDateTime(%q) = false, want true", ok)
			}
		}
		for _, bad := range []string{
			"2026-11-26T10:00:00+00:00",
			"2026-11-26T10:00:00-05:00",
			"2026-11-26t10:00:00Z",
			"2026-11-26T10:00:00z",
			"2026-11-26 10:00:00Z",
			"2026-11-26T10:00:00.",
			"2026-11-26T10:00:00.Z",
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

func TestErrorBoundsAndUnwrap(t *testing.T) {
	// R3-11: duplicate key of 64 escaped NUL bytes must stay <= 256 bytes after quoting.
	nulKey := strings.Repeat(`\u0000`, 64)
	dup := `{"` + nulKey + `":1,"` + nulKey + `":2}`
	_, err := Decode("faro/api-write.v1#/$defs/accepted", []byte(dup))
	if err == nil {
		t.Fatal("accepted duplicate escaped NUL key")
	}
	if len(err.Error()) > maxErrorTotalBytes {
		t.Errorf("duplicate key error len = %d > %d: %s", len(err.Error()), maxErrorTotalBytes, err.Error())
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

	// Hostres lease request: null or absent wait_timeout_s accepted; integer rejected.
	for _, body := range []string{
		`{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none","wait_timeout_s":null}`,
		`{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none"}`,
	} {
		lr, err := Decode("faro/common.v1#/$defs/hostres_lease_request", []byte(body))
		if err != nil {
			t.Errorf("hostres_lease_request rejected valid %s: %v", body, err)
			continue
		}
		out, err := json.Marshal(lr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode("faro/common.v1#/$defs/hostres_lease_request", out); err != nil {
			t.Errorf("hostres_lease_request rejected its own marshaled output %s: %v", out, err)
		}
	}
	if _, err := Decode("faro/common.v1#/$defs/hostres_lease_request", []byte(`{"request_id":"req-1","class":"work","cpu_tokens":1,"mem_mib":1024,"gpu":"none","wait_timeout_s":0}`)); err == nil {
		t.Error("hostres_lease_request accepted integer wait_timeout_s")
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

