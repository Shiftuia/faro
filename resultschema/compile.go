package resultschema

import (
	"errors"
	"io/fs"
	"strings"
	"sync"

	"github.com/Shiftuia/faro/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	faroBaseURL  = "https://faro.invalid/faro/"
	envelopeFile = "result-envelope.v1.json"
	envelopeURL  = faroBaseURL + envelopeFile
)

type compiledSchema struct {
	sch *jsonschema.Schema
}

// envelopeDoc is contracts/result-envelope.v1.json, parsed once: the one external resource a
// result schema's $ref may reach, offline, never over the network.
var envelopeDoc = sync.OnceValues(func() (map[string]any, error) {
	data, err := fs.ReadFile(contracts.Faro, envelopeFile)
	if err != nil {
		return nil, err
	}
	v, err := parseStrictJSON(data)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New(envelopeFile + ": root must be a JSON object")
	}
	return m, nil
})

func newCompiler() (*jsonschema.Compiler, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseRegexpEngine(func(string) (jsonschema.Regexp, error) {
		return nil, errors.New("regex forbidden (INV-2)")
	})
	envelope, err := envelopeDoc()
	if err != nil {
		return nil, err
	}
	doc := cloneJSON(envelope).(map[string]any)
	doc["$id"] = envelopeURL
	if err := c.AddResource(envelopeURL, doc); err != nil {
		return nil, err
	}
	return c, nil
}

// compile compiles raw against the agent profile's one external resource, rewriting the one
// $ref it may hold (already confirmed by checkQuestionShape) to the envelope's absolute URL, so
// resolution never depends on relative-URL conventions between the two documents.
func compile(id string, raw []byte) (*compiledSchema, error) {
	v, err := parseStrictJSON(raw)
	if err != nil {
		return nil, err
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("root must be a JSON object")
	}
	rewriteRef(doc, envelopeQuestionRef, envelopeURL+"#/$defs/question")
	url := faroBaseURL + strings.TrimPrefix(id, "faro/") + ".json"
	doc["$id"] = url

	c, err := newCompiler()
	if err != nil {
		return nil, err
	}
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil, err
	}
	return &compiledSchema{sch: sch}, nil
}

// rewriteRef replaces every "$ref": from with "$ref": to anywhere in node.
func rewriteRef(node any, from, to string) {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && ref == from {
			v["$ref"] = to
			return
		}
		for _, child := range v {
			rewriteRef(child, from, to)
		}
	case []any:
		for _, child := range v {
			rewriteRef(child, from, to)
		}
	}
}

func cloneJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSON(val)
		}
		return out
	default:
		return v
	}
}
