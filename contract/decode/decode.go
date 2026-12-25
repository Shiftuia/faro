package decode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

var decimalType = reflect.TypeFor[contract.Decimal]()

// DefaultMaxMessageBytes is the default (and maximum) byte budget enforced before parsing any message (1 MiB).
const DefaultMaxMessageBytes = 1 << 20

const (
	faroBaseURL        = "https://faro.invalid/"
	faroIDPrefix       = "faro/"
	maxJSONDepth       = 64
	maxNumberBytes     = 32
	maxNumberExponent  = 1000
	maxErrorValueBytes = 64
	maxErrorTotalBytes = 256
)

var (
	compiledSchemas    map[string]*jsonschema.Schema
	compiledSchemaDocs map[string]any
)

func init() {
	var err error
	if compiledSchemas, compiledSchemaDocs, err = compileEmbeddedSchemas(registeredKeys()); err != nil {
		panic(fmt.Sprintf("contract/decode: compile embedded schemas: %v", err))
	}
}

func cloneJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneJSONValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSONValue(val)
		}
		return out
	default:
		return x
	}
}

// SchemaDocuments returns deep copies of the schema documents handed to the compiler
// for every embedded faro schema ("<name>.v1.json").
func SchemaDocuments() map[string]any {
	out := make(map[string]any, len(compiledSchemaDocs))
	for k, v := range compiledSchemaDocs {
		out[k] = cloneJSONValue(v)
	}
	return out
}

func compileEmbeddedSchemas(keys []string) (map[string]*jsonschema.Schema, map[string]any, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.UseRegexpEngine(func(string) (jsonschema.Regexp, error) {
		return nil, errors.New("regex forbidden (NFR-19)")
	})
	registerProjectFormats(c)

	docs := make(map[string]any)

	// Load faro schemas with absolutised $id so relative file-name $refs resolve offline.
	faroEntries, err := fs.ReadDir(contracts.Faro, ".")
	if err != nil {
		return nil, nil, err
	}
	for _, e := range faroEntries {
		if e.IsDir() || !isFaroSchemaFile(e.Name()) {
			continue
		}
		data, err := fs.ReadFile(contracts.Faro, e.Name())
		if err != nil {
			return nil, nil, err
		}
		m, err := parseStrictObject(data, DefaultMaxMessageBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		absURL := faroBaseURL + faroIDPrefix + e.Name()
		m["$id"] = absURL
		if err := c.AddResource(absURL, m); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		docs[e.Name()] = m
	}

	out := make(map[string]*jsonschema.Schema, len(keys))
	for _, key := range keys {
		url, err := keyToURL(key)
		if err != nil {
			return nil, nil, err
		}
		sch, err := c.Compile(url)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", key, err)
		}
		out[key] = sch
	}
	return out, docs, nil
}

// isFaroSchemaFile reports whether name is a versioned faro contract schema (*.v1.json to *.v5.json); one
// contract may move to a new version while every other keeps its own.
func isFaroSchemaFile(name string) bool {
	return strings.HasSuffix(name, ".v1.json") || strings.HasSuffix(name, ".v2.json") || strings.HasSuffix(name, ".v3.json") ||
		strings.HasSuffix(name, ".v4.json") || strings.HasSuffix(name, ".v5.json")
}

func keyToURL(key string) (string, error) {
	base, frag, hasFrag := strings.Cut(key, "#")
	if !strings.HasPrefix(base, faroIDPrefix) {
		return "", fmt.Errorf("invalid schema key %q", key)
	}
	u := faroBaseURL + base + ".json"
	if hasFrag {
		u += "#" + frag
	}
	return u, nil
}

func clampMaxBytes(maxBytes int) int {
	if maxBytes <= 0 || maxBytes > DefaultMaxMessageBytes {
		return DefaultMaxMessageBytes
	}
	return maxBytes
}

func allASCIIHex(s string) bool {
	for i := range len(s) {
		if !isASCIIHex(s[i]) {
			return false
		}
	}
	return true
}

// nextEscapedTokenLen returns the byte length of the next token in s so truncation
// never splits a Go escape sequence (\xNN, \uNNNN, \UNNNNNNNN, \n, \\, \", ...) or a UTF-8 rune.
func nextEscapedTokenLen(s string) int {
	if s[0] == '\\' && len(s) >= 2 {
		switch s[1] {
		case 'x':
			if len(s) >= 4 && allASCIIHex(s[2:4]) {
				return 4
			}
		case 'u':
			if len(s) >= 6 && allASCIIHex(s[2:6]) {
				return 6
			}
		case 'U':
			if len(s) >= 10 && allASCIIHex(s[2:10]) {
				return 10
			}
		case 'a', 'b', 'f', 'n', 'r', 't', 'v', '\\', '"', '\'':
			return 2
		}
	}
	_, size := utf8.DecodeRuneInString(s)
	return max(size, 1)
}

func truncateBytes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	const ellipsis = "..."
	if maxLen <= len(ellipsis) {
		return ellipsis[:maxLen]
	}
	budget := maxLen - len(ellipsis)
	n := 0
	for n < len(s) {
		step := nextEscapedTokenLen(s[n:])
		if n+step > budget {
			break
		}
		n += step
	}
	return s[:n] + ellipsis
}

// escapeErrorSegment escapes control characters and non-printable bytes in an input-derived
// segment first, then caps the escaped segment at maxErrorValueBytes (64 bytes).
func escapeErrorSegment(s string) string {
	quoted := strconv.Quote(s)
	escaped := quoted[1 : len(quoted)-1]
	return truncateBytes(escaped, maxErrorValueBytes)
}

// quoteErrorSegment escapes an input-derived segment first, caps it so the entire quoted
// token stays within maxErrorValueBytes (64 bytes), and wraps it in double quotes.
func quoteErrorSegment(s string) string {
	quoted := strconv.Quote(s)
	escaped := quoted[1 : len(quoted)-1]
	return `"` + truncateBytes(escaped, maxErrorValueBytes-2) + `"`
}

type boundedError struct {
	msg   string
	cause error
}

func (e *boundedError) Error() string { return e.msg }
func (e *boundedError) Unwrap() error { return e.cause }

func boundError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if len(msg) <= maxErrorTotalBytes {
		return err
	}
	return &boundedError{msg: truncateBytes(msg, maxErrorTotalBytes), cause: err}
}

// readBounded reads from r up to limit bytes without ever buffering past limit bytes.
func readBounded(r io.Reader, limit int) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil reader")
	}
	var out []byte
	var chunk [4096]byte
	for len(out) < limit {
		want := min(len(chunk), limit-len(out))
		n, err := r.Read(chunk[:want])
		if n > 0 {
			if len(out)+n > cap(out) {
				newCap := min(max(cap(out)*2, 512, len(out)+n), limit)
				grown := make([]byte, len(out), newCap)
				copy(grown, out)
				out = grown
			}
			out = append(out, chunk[:n]...)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if n, err := io.CopyN(io.Discard, r, 1); n > 0 {
		return nil, fmt.Errorf("input exceeds limit of %d bytes", limit)
	} else if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return out, nil
}

func parseHex4(b []byte) (uint16, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var v uint16
	for i := range 4 {
		c := b[i]
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint16(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

func isJSONNumberByte(c byte) bool {
	return (c >= '0' && c <= '9') || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E'
}

// validateJSONLexical scans JSON bytes in a single zero-alloc pass to reject unpaired UTF-16
// surrogate escapes and number literals longer than maxNumberBytes (32).
func validateJSONLexical(data []byte) error {
	for i := 0; i < len(data); {
		c := data[i]
		if c == '"' {
			i++
			for i < len(data) {
				b := data[i]
				if b == '"' {
					i++
					break
				}
				if b != '\\' {
					i++
					continue
				}
				if i+1 >= len(data) {
					return nil
				}
				if data[i+1] != 'u' {
					i += 2
					continue
				}
				r1, ok := parseHex4(data[i+2:])
				if !ok {
					i += 2
					continue
				}
				if r1 >= 0xDC00 && r1 <= 0xDFFF {
					return errors.New("invalid UTF-8: unpaired low surrogate escape")
				}
				if r1 >= 0xD800 && r1 <= 0xDBFF {
					if i+12 > len(data) || data[i+6] != '\\' || data[i+7] != 'u' {
						return errors.New("invalid UTF-8: unpaired high surrogate escape")
					}
					r2, ok2 := parseHex4(data[i+8:])
					if !ok2 || r2 < 0xDC00 || r2 > 0xDFFF {
						return errors.New("invalid UTF-8: unpaired high surrogate escape")
					}
					i += 12
					continue
				}
				i += 6
			}
			continue
		}
		if (c >= '0' && c <= '9') || c == '-' {
			start := i
			i++
			for i < len(data) && isJSONNumberByte(data[i]) {
				i++
				if i-start > maxNumberBytes {
					return fmt.Errorf("number literal exceeds %d bytes: %s", maxNumberBytes, quoteErrorSegment(string(data[start:i])))
				}
			}
			continue
		}
		i++
	}
	return nil
}

// parseStrictObject parses one JSON object in a single pass with UseNumber(), enforcing
// the byte limit its entry point fixed, valid UTF-8, bounded number literals, no
// duplicate keys, and RFC 8259 trailing bytes.
func parseStrictObject(data []byte, limit int) (map[string]any, error) {
	if len(data) > limit {
		return nil, fmt.Errorf("input size %d exceeds limit %d bytes", len(data), limit)
	}
	if err := validateJSONLexical(data); err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, errors.New("input is not valid UTF-8")
	}
	dec := json.NewDecoder(io.LimitReader(bytes.NewReader(data), int64(limit)))
	dec.UseNumber()
	val, err := parseValue(dec, 0)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("JSON input must be an object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON object")
	}
	if off := dec.InputOffset(); off >= 0 && int(off) < len(data) {
		for _, b := range data[off:] {
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
				return nil, fmt.Errorf("invalid trailing byte 0x%02x", b)
			}
		}
	}
	return obj, nil
}

func parseValue(dec *json.Decoder, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		if depth >= maxJSONDepth {
			return nil, errors.New("JSON nesting depth exceeded")
		}
		if v == '{' {
			obj := make(map[string]any)
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := k.(string)
				if !ok {
					return nil, errors.New("expected string object key")
				}
				if _, dup := obj[key]; dup {
					return nil, fmt.Errorf("duplicate member name %s", quoteErrorSegment(key))
				}
				if obj[key], err = parseValue(dec, depth+1); err != nil {
					return nil, err
				}
			}
			if end, err := dec.Token(); err != nil || end != json.Delim('}') {
				return nil, errors.New("expected closing '}'")
			}
			return obj, nil
		}
		if v != '[' {
			return nil, fmt.Errorf("unexpected delimiter %q", v)
		}
		arr := make([]any, 0)
		for dec.More() {
			elem, err := parseValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, elem)
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return nil, errors.New("expected closing ']'")
		}
		return arr, nil
	case json.Number:
		if len(v) > maxNumberBytes {
			return nil, fmt.Errorf("number literal exceeds %d bytes: %s", maxNumberBytes, quoteErrorSegment(string(v)))
		}
		if idx := strings.IndexAny(string(v), "eE"); idx >= 0 {
			if exp, err := strconv.Atoi(string(v)[idx+1:]); err != nil || exp > maxNumberExponent || exp < -maxNumberExponent {
				return nil, fmt.Errorf("number exponent out of bounds in %s", quoteErrorSegment(string(v)))
			}
		}
		return canonicalizeJSONNumber(v), nil
	default:
		return v, nil
	}
}

func isNegativeZeroLiteral(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	hasDigit := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == 'e' || c == 'E' {
			break
		}
		if c == '.' {
			continue
		}
		if c != '0' {
			return false
		}
		hasDigit = true
	}
	return hasDigit
}

func canonicalizeJSONNumber(n json.Number) json.Number {
	if isNegativeZeroLiteral(string(n)) {
		return json.Number("0")
	}
	return n
}

func effectiveDefault(sch *jsonschema.Schema) (any, bool) {
	cur := sch
	for range 32 {
		if cur == nil {
			return nil, false
		}
		if cur.Default != nil {
			return *cur.Default, true
		}
		cur = cur.Ref
	}
	return nil, false
}

func cloneDefaultValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneDefaultValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneDefaultValue(val)
		}
		return out
	case int:
		return json.Number(strconv.Itoa(x))
	case int64:
		return json.Number(strconv.FormatInt(x, 10))
	case float64:
		return json.Number(strconv.FormatFloat(x, 'g', -1, 64))
	default:
		return x
	}
}

func applySchemaDefaults(sch *jsonschema.Schema, v any) {
	if sch == nil || v == nil {
		return
	}
	if sch.Ref != nil {
		applySchemaDefaults(sch.Ref, v)
	}
	switch x := v.(type) {
	case map[string]any:
		for k, propSch := range sch.Properties {
			if child, ok := x[k]; ok {
				applySchemaDefaults(propSch, child)
			} else if def, ok := effectiveDefault(propSch); ok {
				cloned := cloneDefaultValue(def)
				x[k] = cloned
				applySchemaDefaults(propSch, cloned)
			}
		}
		for _, sub := range sch.AllOf {
			applySchemaDefaults(sub, v)
		}
		for _, sub := range sch.OneOf {
			if sub != nil && sub.Validate(v) == nil {
				applySchemaDefaults(sub, v)
			}
		}
		for _, sub := range sch.AnyOf {
			if sub != nil && sub.Validate(v) == nil {
				applySchemaDefaults(sub, v)
			}
		}
		if sch.If != nil {
			if sch.If.Validate(v) == nil {
				applySchemaDefaults(sch.Then, v)
			} else {
				applySchemaDefaults(sch.Else, v)
			}
		}
	case []any:
		itemSch := sch.Items2020
		if itemSch == nil {
			itemSch, _ = sch.Items.(*jsonschema.Schema)
		}
		if itemSch != nil {
			for _, elem := range x {
				applySchemaDefaults(itemSch, elem)
			}
		}
	}
}

func parseExactInt64(n json.Number) (int64, error) {
	s := string(n)
	if !strings.ContainsAny(s, ".eE") {
		return strconv.ParseInt(s, 10, 64)
	}
	neg, mantissa, exp := strings.HasPrefix(s, "-"), strings.TrimPrefix(s, "-"), 0
	if idx := strings.IndexAny(mantissa, "eE"); idx >= 0 {
		var err error
		if exp, err = strconv.Atoi(mantissa[idx+1:]); err != nil {
			return 0, fmt.Errorf("invalid exponent in %s", quoteErrorSegment(s))
		}
		mantissa = mantissa[:idx]
	}
	intPart, fracPart, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(intPart+fracPart, "0")
	exp -= len(fracPart)
	if digits == "" {
		return 0, nil
	}
	if exp < 0 {
		if -exp > len(digits) || strings.TrimRight(digits[len(digits)+exp:], "0") != "" {
			return 0, fmt.Errorf("%s is not an integer", quoteErrorSegment(s))
		}
		digits, exp = digits[:len(digits)+exp], 0
	}
	if len(digits)+exp > 19 {
		return 0, fmt.Errorf("integer %s overflows int64", quoteErrorSegment(s))
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(digits)
	b.WriteString(strings.Repeat("0", exp))
	return strconv.ParseInt(b.String(), 10, 64)
}

func populateValue(dst reflect.Value, src any) error {
	if src == nil {
		dst.SetZero()
		return nil
	}
	if dst.Type() == decimalType {
		n, ok := src.(json.Number)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		dst.SetString(string(canonicalizeJSONNumber(n)))
		return nil
	}
	if dst.Type() == brokerRefType {
		// keepBrokerRefs fills it from the source bytes.
		return nil
	}
	switch dst.Kind() {
	case reflect.Interface:
		dst.Set(reflect.ValueOf(src))
	case reflect.Pointer:
		elem := reflect.New(dst.Type().Elem())
		if err := populateValue(elem.Elem(), src); err != nil {
			return err
		}
		dst.Set(elem.Convert(dst.Type()))
	case reflect.Struct:
		m, ok := src.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		for i := range dst.Type().NumField() {
			name, _, _ := strings.Cut(dst.Type().Field(i).Tag.Get("json"), ",")
			if val, ok := m[name]; name != "" && name != "-" && ok {
				if err := populateValue(dst.Field(i), val); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
		}
	case reflect.Map:
		m, ok := src.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		out := reflect.MakeMapWithSize(dst.Type(), len(m))
		for k, v := range m {
			ev := reflect.New(dst.Type().Elem()).Elem()
			if err := populateValue(ev, v); err != nil {
				return fmt.Errorf("%s: %w", escapeErrorSegment(k), err)
			}
			out.SetMapIndex(reflect.ValueOf(k), ev)
		}
		dst.Set(out)
	case reflect.Slice:
		arr, ok := src.([]any)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		out := reflect.MakeSlice(dst.Type(), len(arr), len(arr))
		for i, v := range arr {
			if err := populateValue(out.Index(i), v); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		dst.Set(out)
	case reflect.String:
		if s, ok := src.(string); ok {
			dst.SetString(s)
		} else {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
	case reflect.Bool:
		if b, ok := src.(bool); ok {
			dst.SetBool(b)
		} else {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := src.(json.Number)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		if v, err := parseExactInt64(n); err != nil || dst.OverflowInt(v) {
			return fmt.Errorf("invalid integer %s for %s", quoteErrorSegment(string(n)), dst.Type())
		} else {
			dst.SetInt(v)
		}
	case reflect.Float32, reflect.Float64:
		n, ok := src.(json.Number)
		if !ok {
			return fmt.Errorf("unexpected %T for %s", src, dst.Type())
		}
		if v, err := strconv.ParseFloat(string(n), dst.Type().Bits()); err != nil {
			return fmt.Errorf("invalid float %s for %s", quoteErrorSegment(string(n)), dst.Type())
		} else {
			dst.SetFloat(v)
		}
	case reflect.Invalid, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Uintptr, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.Chan,
		reflect.Func, reflect.UnsafePointer:
		return fmt.Errorf("unsupported target type %s", dst.Type())
	}
	return nil
}

type boundedValidationError struct {
	msg string
	err *jsonschema.ValidationError
}

func (e *boundedValidationError) Error() string { return e.msg }
func (e *boundedValidationError) Unwrap() error { return e.err }

func formatInstanceLocation(loc []string) string {
	if len(loc) == 0 {
		return "/"
	}
	var b strings.Builder
	for _, seg := range loc {
		b.WriteByte('/')
		seg = strings.ReplaceAll(seg, "~", "~0")
		seg = strings.ReplaceAll(seg, "/", "~1")
		b.WriteString(escapeErrorSegment(seg))
	}
	return b.String()
}

func validationErrorKeyword(ve *jsonschema.ValidationError) string {
	if ve != nil && ve.ErrorKind != nil {
		if kp := ve.ErrorKind.KeywordPath(); len(kp) > 0 {
			return strings.Join(kp, "/")
		}
	}
	return "schema"
}

func selectFirstLeaf(ve *jsonschema.ValidationError) (ptr, kw string) {
	hasBest := false
	var walk func(n *jsonschema.ValidationError)
	walk = func(n *jsonschema.ValidationError) {
		if n == nil {
			return
		}
		if len(n.Causes) == 0 {
			p := formatInstanceLocation(n.InstanceLocation)
			k := validationErrorKeyword(n)
			if !hasBest || p < ptr || (p == ptr && k < kw) {
				ptr, kw, hasBest = p, k, true
			}
			return
		}
		for _, c := range n.Causes {
			walk(c)
		}
	}
	walk(ve)
	if !hasBest {
		return formatInstanceLocation(ve.InstanceLocation), validationErrorKeyword(ve)
	}
	return ptr, kw
}

// UnknownKeys names the keys a document's additionalProperties check refused, in the order the
// validator found them, for a caller whose own document it is (the terse error never echoes input,
// which a remote client wrote): the daemon's configuration file, whose owner reads the refusal.
func UnknownKeys(err error) []string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return nil
	}
	var keys []string
	var walk func(n *jsonschema.ValidationError)
	walk = func(n *jsonschema.ValidationError) {
		if extra, ok := n.ErrorKind.(*kind.AdditionalProperties); ok {
			keys = append(keys, extra.Properties...)
		}
		for _, c := range n.Causes {
			walk(c)
		}
	}
	walk(ve)
	return keys
}

func wrapValidationError(err error) error {
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return errors.New(truncateBytes(err.Error(), maxErrorTotalBytes))
	}
	ptr, kw := selectFirstLeaf(ve)
	msg := fmt.Sprintf("validation failed at %s (%s)", ptr, kw)
	if len(msg) > maxErrorTotalBytes {
		msg = truncateBytes(msg, maxErrorTotalBytes)
	}
	return &boundedValidationError{msg: msg, err: ve}
}

func decodeWithSchema[T any](sch *jsonschema.Schema, data []byte, maxBytes int, history bool) (*T, error) {
	obj, err := parseStrictObject(data, maxBytes)
	if err != nil {
		return nil, boundError(err)
	}
	if history {
		dropUndeclared([]*jsonschema.Schema{sch}, obj)
	}
	if err := sch.Validate(obj); err != nil {
		return nil, wrapValidationError(err)
	}
	applySchemaDefaults(sch, obj)
	var out T
	if err := populateValue(reflect.ValueOf(&out).Elem(), obj); err != nil {
		return nil, boundError(err)
	}
	if err := keepBrokerRefs(reflect.ValueOf(&out).Elem(), data); err != nil {
		return nil, boundError(err)
	}
	return &out, nil
}
