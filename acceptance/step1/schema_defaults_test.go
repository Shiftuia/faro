package acceptance_test

import (
	"strings"
	"testing"
)

// TestNoDefaultOnARequiredProperty: a `default` on a required property can never apply, so none exists; the only
// nonzero default, config.v1 hostres.session_ttl_s (300), therefore belongs to an optional property.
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
