// Package resultschema loads, compiles and validates against an agent result schema: a file under
// work_types_dir/schemas an execute stage names by output_contract. It checks the schema uses only
// the agent keyword profile, derives its agent-facing wire copy, and validates a reported body
// against it, the agent-text rule and the envelope question, once, for the worker.
package resultschema

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/jcs"
)

// envelopeQuestionRef is the one $ref an agent result schema may carry: the envelope's question,
// non-null exactly when its stage's routing key leads to a decision gate.
const envelopeQuestionRef = "faro/result-envelope.v1#/$defs/question"

// Schema is one loaded, validated result schema.
type Schema struct {
	id          contract.OutputContract
	sum         contract.SHA256
	raw         []byte
	doc         map[string]any
	wire        []byte
	routingKeys []contract.StageOutcome
	members     []string
	hasQuestion bool
	compiled    *compiledSchema
}

// ID is the schema's output_contract, "faro/" + its file name minus ".json".
func (s *Schema) ID() contract.OutputContract { return s.id }

// SHA256 is the SHA-256 of the RFC 8785 canonical form of the bytes Parse read.
func (s *Schema) SHA256() contract.SHA256 { return s.sum }

// JSON is the schema's bytes, exactly as Parse read them.
func (s *Schema) JSON() []byte { return append([]byte(nil), s.raw...) }

// RoutingKeys is the schema's root status enum, in declared order.
func (s *Schema) RoutingKeys() []contract.StageOutcome { return slices.Clone(s.routingKeys) }

// Members is the schema's top-level properties, sorted: what an outcome rule may name.
func (s *Schema) Members() []string { return slices.Clone(s.members) }

// Wire is the schema's agent-facing copy, derived at Parse: the envelope question (when the schema
// carries one) inlined under local $defs, every keyword outside the wire profile stripped.
func (s *Schema) Wire() []byte { return append([]byte(nil), s.wire...) }

// HasQuestion reports whether the schema's root carries the envelope's question property.
func (s *Schema) HasQuestion() bool { return s.hasQuestion }

// Parse loads a result schema file (work_types_dir/schemas/<file>), checking it uses only the
// agent keyword profile, closes every object, names a status enum as its routing keys and, where
// it names a "question" property, embeds the envelope's exactly. file names the bytes
// ("result.<work-type>.v1.json"); its $id must be "faro/" + file minus ".json".
func Parse(file string, raw []byte) (*Schema, error) {
	v, err := parseStrictJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("resultschema: %s: root must be a JSON object", file)
	}

	id, _ := doc["$id"].(string)
	wantID := "faro/" + strings.TrimSuffix(file, ".json")
	if id == "" || id != wantID {
		return nil, fmt.Errorf("resultschema: %s: $id %q does not match file (want %q)", file, id, wantID)
	}
	if t, _ := doc["type"].(string); t != "object" {
		return nil, fmt.Errorf("resultschema: %s: root type must be %q", file, "object")
	}
	if err := checkKeywordProfile(doc, ""); err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	routingKeys, err := statusRoutingKeys(doc)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}

	compiled, err := compile(id, raw)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	wire, err := deriveWire(doc)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	canon, err := jcs.CanonicalJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}
	sum := sha256.Sum256(canon)

	props, _ := doc["properties"].(map[string]any)
	_, hasQuestion := props["question"]

	walkDoc, err := resolveQuestionRefs(doc)
	if err != nil {
		return nil, fmt.Errorf("resultschema: %s: %w", file, err)
	}

	return &Schema{
		id:          contract.OutputContract(id),
		sum:         contract.SHA256(hex.EncodeToString(sum[:])),
		raw:         append([]byte(nil), raw...),
		doc:         walkDoc,
		wire:        wire,
		routingKeys: routingKeys,
		members:     slices.Sorted(maps.Keys(props)),
		hasQuestion: hasQuestion,
		compiled:    compiled,
	}, nil
}

// resolveQuestionRefs returns a deep copy of doc with every node of exactly {"$ref":
// envelopeQuestionRef} replaced by the envelope's own $defs/question, object type and x-faro-text
// annotations included. checkKeywordProfile already confirmed every such $ref sits exactly where
// checkQuestionShape allows it, so the instance walk (X-7) can treat a declared question like any
// other property, matching its one object branch by type the same way resolveNode matches any
// other anyOf.
func resolveQuestionRefs(doc map[string]any) (map[string]any, error) {
	envelope, err := envelopeDoc()
	if err != nil {
		return nil, err
	}
	defs, _ := envelope["$defs"].(map[string]any)
	q, ok := defs["question"].(map[string]any)
	if !ok {
		return nil, errors.New(envelopeFile + ": missing $defs/question")
	}
	return inlineQuestionRef(doc, q).(map[string]any), nil
}

func inlineQuestionRef(node any, replacement map[string]any) any {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && ref == envelopeQuestionRef {
			return cloneJSON(replacement)
		}
		out := make(map[string]any, len(v))
		for k, val := range v {
			out[k] = inlineQuestionRef(val, replacement)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, val := range v {
			out[i] = inlineQuestionRef(val, replacement)
		}
		return out
	default:
		return node
	}
}

// parseStrictJSON decodes one JSON value, rejecting a duplicate member name at any nesting level
// and any trailing token, so a schema or body cannot hide a duplicate key from the rest of the
// load (INV-4).
func parseStrictJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := parseStrictValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON value")
	}
	return v, nil
}

func parseStrictValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := kt.(string)
			if !ok {
				return nil, errors.New("expected string object key")
			}
			if _, dup := obj[key]; dup {
				return nil, fmt.Errorf("duplicate member %q", key)
			}
			val, err := parseStrictValue(dec)
			if err != nil {
				return nil, err
			}
			obj[key] = val
		}
		if end, err := dec.Token(); err != nil || end != json.Delim('}') {
			return nil, errors.New("expected closing '}'")
		}
		return obj, nil
	case '[':
		arr := make([]any, 0)
		for dec.More() {
			val, err := parseStrictValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return nil, errors.New("expected closing ']'")
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected delimiter %q", delim)
	}
}

// validKey enforces common.v1 $defs/key: 1..64 valid UTF-8 runes with no ASCII whitespace or
// control bytes (0x00..0x20, 0x7F), checked byte by byte (INV-2: no regex).
func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}
