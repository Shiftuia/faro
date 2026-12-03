// Package jcs serializes a schema-validated JSON document into its RFC 8785 (JCS)
// canonical form, stdlib-only so the generator and every package hashing a document
// can depend on it without pulling in anything it might itself generate.
package jcs

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// maxSafeInt is IEEE 754's exact consecutive integer bound (2^53 - 1). Rejecting
// numbers beyond this bound guarantees RFC 8785 JCS never folds two distinct
// integer values onto the same hash.
const maxSafeInt = 1<<53 - 1

// CanonicalJSON returns the RFC 8785 form of a schema-validated document. Intake
// hashes a caller's task spec in this form; worktype hashes a declaration's bytes
// the same way for its SHA256 reference.
func CanonicalJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("jcs: trailing tokens in JSON")
	}
	var buf bytes.Buffer
	if err := writeCanonicalValue(&buf, val); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		writeCanonicalString(buf, x)
	case json.Number:
		if err := checkSafeNumber(x); err != nil {
			return err
		}
		return writeCanonicalNumber(buf, x)
	case []any:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, compareUTF16)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeCanonicalString(buf, k)
			buf.WriteByte(':')
			if err := writeCanonicalValue(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return errors.New("jcs: unsupported JSON value type")
	}
	return nil
}

// writeCanonicalString writes s as a JSON string per RFC 8785 section 3.2.2.2 (no HTML escaping).
func writeCanonicalString(buf *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r >= 0 && r < 0x20 {
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[(r>>4)&0xf])
				buf.WriteByte(hexDigits[r&0xf])
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

func checkSafeNumber(n json.Number) error {
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return errors.New("jcs: invalid JSON number")
	}
	if math.Abs(f) > maxSafeInt {
		return errors.New("jcs: number exceeds 2^53-1 safe JCS integer bound")
	}
	return nil
}

// writeCanonicalNumber serializes a JSON number using one RFC 8785 section 3.2.2.3 (ES6 Number::toString) serializer.
func writeCanonicalNumber(buf *bytes.Buffer, n json.Number) error {
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return errors.New("jcs: invalid JSON number")
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	if f < 0 {
		buf.WriteByte('-')
		f = -f
	}
	// Go's FormatFloat with 'e' and prec -1 computes the shortest round-trip decimal
	// digits with round-to-even (Ryu), matching ECMAScript Number::toString.
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	mant, expStr, ok := strings.Cut(sci, "e")
	if !ok {
		return errors.New("jcs: unexpected float format")
	}
	exp, err := strconv.Atoi(expStr)
	if err != nil {
		return errors.New("jcs: invalid float exponent")
	}
	digits := strings.ReplaceAll(mant, ".", "")
	k := len(digits)
	point := exp + 1

	switch {
	case k <= point && point <= 21:
		buf.WriteString(digits)
		for range point - k {
			buf.WriteByte('0')
		}
	case 0 < point && point <= 21:
		buf.WriteString(digits[:point])
		buf.WriteByte('.')
		buf.WriteString(digits[point:])
	case -6 < point && point <= 0:
		buf.WriteString("0.")
		for range -point {
			buf.WriteByte('0')
		}
		buf.WriteString(digits)
	default:
		if k == 1 {
			buf.WriteString(digits)
		} else {
			buf.WriteByte(digits[0])
			buf.WriteByte('.')
			buf.WriteString(digits[1:])
		}
		buf.WriteByte('e')
		if exp >= 0 {
			buf.WriteByte('+')
			buf.WriteString(strconv.Itoa(exp))
		} else {
			buf.WriteByte('-')
			buf.WriteString(strconv.Itoa(-exp))
		}
	}
	return nil
}

// compareUTF16 compares two UTF-8 strings by UTF-16 code units (RFC 8785 section 3.2.3).
func compareUTF16(a, b string) int {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := min(len(ua), len(ub))
	for i := range n {
		if ua[i] < ub[i] {
			return -1
		}
		if ua[i] > ub[i] {
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	if len(ua) > len(ub) {
		return 1
	}
	return 0
}
