package decode

import (
	"fmt"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// DecodeHistory decodes a document Faro itself stored in an earlier release, such as a pinned
// declaration or the job of a past start command. Such a document is history: a member that
// today's schema no longer declares at a place the schema closes (a field a later release
// removed) is dropped before validation, so the read does not fail on it. Everything else is as
// strict as Decode: malformed JSON, a missing required member, a wrong type or value still fail.
// A write path (config, intake, a new command) never uses it.
func DecodeHistory(schema string, data []byte) (any, error) {
	if dec, ok := boundedDecoders[schema]; ok {
		return dec(data, DefaultMaxMessageBytes, true)
	}
	return nil, boundError(fmt.Errorf("unknown schema %s", quoteErrorSegment(schema)))
}

// maxSchemaHops bounds how many applicator and reference hops one instance location may follow,
// so a recursive schema cannot loop.
const maxSchemaHops = 256

// dropUndeclared removes, at every object of v, each member no schema of the location declares,
// when one of them closes the object (additionalProperties false) and none opens it (true or a
// schema). It never removes a member any branch of an anyOf, oneOf, allOf or if names.
func dropUndeclared(schemas []*jsonschema.Schema, v any) {
	at := applicable(schemas)
	switch x := v.(type) {
	case map[string]any:
		closed, open := false, false
		for _, s := range at {
			switch ap := s.AdditionalProperties.(type) {
			case bool:
				closed, open = closed || !ap, open || ap
			case *jsonschema.Schema:
				open = true
			}
		}
		for k, child := range x {
			children := memberSchemas(at, k)
			if len(children) == 0 && closed && !open {
				delete(x, k)
				continue
			}
			dropUndeclared(children, child)
		}
	case []any:
		for i, elem := range x {
			dropUndeclared(itemSchemas(at, i), elem)
		}
	}
}

// applicable lists schemas and every schema their references and applicators reach at the same
// instance location.
func applicable(schemas []*jsonschema.Schema) []*jsonschema.Schema {
	seen := map[*jsonschema.Schema]bool{}
	var out []*jsonschema.Schema
	queue := append([]*jsonschema.Schema(nil), schemas...)
	for len(queue) > 0 && len(seen) < maxSchemaHops {
		s := queue[0]
		queue = queue[1:]
		if s == nil || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		queue = append(queue, s.Ref, s.If, s.Then, s.Else)
		queue = append(queue, s.AllOf...)
		queue = append(queue, s.AnyOf...)
		queue = append(queue, s.OneOf...)
	}
	return out
}

// memberSchemas lists the schemas member k of an object meets: its declared property schemas,
// and a schema-valued additionalProperties where the property is not declared.
func memberSchemas(at []*jsonschema.Schema, k string) []*jsonschema.Schema {
	var out []*jsonschema.Schema
	for _, s := range at {
		if p, ok := s.Properties[k]; ok {
			out = append(out, p)
		} else if ap, ok := s.AdditionalProperties.(*jsonschema.Schema); ok {
			out = append(out, ap)
		}
	}
	return out
}

// itemSchemas lists the schemas element i of an array meets.
func itemSchemas(at []*jsonschema.Schema, i int) []*jsonschema.Schema {
	var out []*jsonschema.Schema
	for _, s := range at {
		switch {
		case i < len(s.PrefixItems):
			out = append(out, s.PrefixItems[i])
		case s.Items2020 != nil:
			out = append(out, s.Items2020)
		}
		switch items := s.Items.(type) {
		case *jsonschema.Schema:
			out = append(out, items)
		case []*jsonschema.Schema:
			if i < len(items) {
				out = append(out, items[i])
			}
		}
	}
	return out
}
