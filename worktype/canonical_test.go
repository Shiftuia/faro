package worktype

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWriteCanonicalNumberRFC8785(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"0", "0"},
		{"-0", "0"},
		{"-0.0", "0"},
		{"1", "1"},
		{"1000000", "1000000"},
		{"1000000.0", "1000000"},
		{"1e6", "1000000"},
		{"1000000.000", "1000000"},
		{"4.50", "4.5"},
		{"2e-3", "0.002"},
		{"0.000001", "0.000001"},
		{"1e-6", "0.000001"},
		{"0.0000001", "1e-7"},
		{"1e-7", "1e-7"},
		{"1e20", "100000000000000000000"},
		{"1e21", "1e+21"},
		{"1E30", "1e+30"},
		{"333333333.33333329", "333333333.3333333"},
		{"0.000000000000000000000000001", "1e-27"},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		if err := writeCanonicalNumber(&buf, json.Number(tc.in)); err != nil {
			t.Fatalf("writeCanonicalNumber(%q): %v", tc.in, err)
		}
		if got := buf.String(); got != tc.want {
			t.Errorf("writeCanonicalNumber(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
