package acceptance_test

// contracts/api.v1.yaml checks (validate_contracts.py check 8): the document is parsed with a real YAML parser
// (gopkg.in/yaml.v3) and its mapping nodes are walked for operations, request and response bodies and every `$ref`,
// however the key is quoted. Review 0005 R1-8: a line scan misses a syntax error and a quoted "$ref" key.

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// openAPIRef is one external $ref of an OpenAPI document.
type openAPIRef struct {
	key  string // registry key form, e.g. "faro/api-read.v1#/$defs/task_list"
	raw  string
	line int
	body bool // the ref is the schema of a request or response body (…/content/application/json/schema/$ref)
}

// parseOpenAPI parses an OpenAPI document and returns its root mapping. It fails on a YAML error (duplicate keys
// included), on a root that is not a mapping, and on a document without `openapi` and `paths`.
func parseOpenAPI(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, errors.New("more than one YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the root is not a mapping")
	}
	root := doc.Content[0]
	if mappingValue(root, "openapi") == nil || mappingValue(root, "paths") == nil {
		return nil, errors.New("no openapi or paths member")
	}
	// A yaml.Node keeps duplicate mapping keys; YAML 1.2 forbids them, so reject them here.
	var dup error
	var check func(n *yaml.Node)
	check = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i+1 < len(n.Content); i += 2 {
				if k := n.Content[i].Value; seen[k] && dup == nil {
					dup = fmt.Errorf("line %d: duplicate key %q", n.Content[i].Line, k)
				} else {
					seen[k] = true
				}
			}
		}
		for _, c := range n.Content {
			check(c)
		}
	}
	check(root)
	if dup != nil {
		return nil, dup
	}
	return root, nil
}

func mustParseOpenAPI(t *testing.T) *yaml.Node {
	t.Helper()
	root, err := parseOpenAPI(readRepoFile(t, "contracts/api.v1.yaml"))
	if err != nil {
		t.Fatalf("contracts/api.v1.yaml does not parse: %v", err)
	}
	return root
}

// mappingValue returns the value node of key in a mapping node, or nil.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// walkYAML calls visit for every key/value pair of every mapping below node; path joins the keys (and sequence
// indices) with " > ", so keys that contain "/" (paths, media types) stay unambiguous.
func walkYAML(node *yaml.Node, path string, visit func(path string, key, value *yaml.Node)) {
	switch node.Kind {
	case yaml.DocumentNode:
		for _, c := range node.Content {
			walkYAML(c, path, visit)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			k, v := node.Content[i], node.Content[i+1]
			visit(path, k, v)
			walkYAML(v, path+" > "+k.Value, visit)
		}
	case yaml.SequenceNode:
		for i, c := range node.Content {
			walkYAML(c, fmt.Sprintf("%s > %d", path, i), visit)
		}
	case yaml.ScalarNode, yaml.AliasNode:
		// leaves: nothing below them to walk (listed so the switch is exhaustive, review 0006 R2-2)
	}
}

// refsOf returns every external $ref (a $ref whose value does not start with "#") below root.
func refsOf(root *yaml.Node) []openAPIRef {
	var out []openAPIRef
	walkYAML(root, "", func(path string, k, v *yaml.Node) {
		if k.Value != "$ref" || v.Kind != yaml.ScalarNode || strings.HasPrefix(v.Value, "#") {
			return
		}
		file, frag, _ := strings.Cut(strings.TrimPrefix(v.Value, "./"), "#")
		key := faroIDPrefix + strings.TrimSuffix(file, ".json")
		if frag != "" {
			key += "#" + frag
		}
		out = append(out, openAPIRef{key, v.Value, k.Line, strings.HasSuffix(path, " > content > application/json > schema")})
	})
	return out
}

// openAPIRefs returns the external $refs of contracts/api.v1.yaml.
func openAPIRefs(t *testing.T) []openAPIRef {
	t.Helper()
	return refsOf(mustParseOpenAPI(t))
}

// operationsOf lists "METHOD /path" for every HTTP method key under paths, sorted.
func operationsOf(root *yaml.Node) []string {
	var ops []string
	paths := mappingValue(root, "paths")
	if paths == nil || paths.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(paths.Content); i += 2 {
		p, item := paths.Content[i].Value, paths.Content[i+1]
		for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"} {
			if mappingValue(item, m) != nil {
				ops = append(ops, strings.ToUpper(m)+" "+p)
			}
		}
	}
	slices.Sort(ops)
	return ops
}

// phase3Operations are the 24 /v1 API operations: phase 3's 13, the work-type read, the switch list, the
// backlog's four task writes (release, labels, priority, archive), a client's task result read, the quota read, the
// owner's signed-in write, the nodes read (task 17707) and the resume of an ended task.
var phase3Operations = []string{
	"GET /v1/events", "GET /v1/health", "GET /v1/insights/{name}", "GET /v1/maintenance/{id}", "GET /v1/nodes", "GET /v1/queue", "GET /v1/quota",
	"GET /v1/stage-runs/{id}", "GET /v1/switches", "GET /v1/tasks", "GET /v1/tasks/{id}", "GET /v1/tasks/{id}/result", "GET /v1/work-types", "POST /v1/gates/{id}/answer",
	"POST /v1/maintenance", "POST /v1/quota/{account}/signed-in", "POST /v1/switches", "POST /v1/tasks", "POST /v1/tasks/{id}/archive", "POST /v1/tasks/{id}/cancel",
	"POST /v1/tasks/{id}/labels", "POST /v1/tasks/{id}/priority", "POST /v1/tasks/{id}/release", "POST /v1/tasks/{id}/resume",
}

// TestOpenAPIRefsResolve: contracts/api.v1.yaml parses as YAML; every external $ref resolves to a node of a faro
// schema; there are request and response bodies; and the paths hold exactly the 23 operations.
func TestOpenAPIRefsResolve(t *testing.T) {
	schemas := loadSchemas(t)
	root := mustParseOpenAPI(t)
	refs := refsOf(root)
	bodies := 0
	for _, r := range refs {
		if _, err := resolveKey(schemas, r.key); err != nil {
			t.Errorf("api.v1.yaml:%d: $ref %s does not resolve: %v", r.line, r.raw, err)
		}
		if r.body {
			bodies++
		}
	}
	if len(refs) < 20 || bodies < 10 {
		t.Errorf("found %d refs (%d bodies); the walk is broken", len(refs), bodies)
	}
	if ops := operationsOf(root); !slices.Equal(ops, phase3Operations) {
		t.Errorf("api.v1.yaml operations\n got %v\nwant %v", ops, phase3Operations)
	}
}

// TestOpenAPIParserCatchesMalformedAndQuotedRefs proves the parser is not a line scan: a syntax error under `info`
// (which leaves every operation and $ref line intact), a duplicate key and a second document are rejected; a quoted
// "$ref" key is found, classified as a body, and its dangling target is reported.
func TestOpenAPIParserCatchesMalformedAndQuotedRefs(t *testing.T) {
	src := string(readRepoFile(t, "contracts/api.v1.yaml"))
	if !strings.Contains(src, "\n  version: v1\n") {
		t.Fatal("api.v1.yaml has no `  version: v1` line to break")
	}
	for what, doc := range map[string]string{
		"an unclosed flow sequence under info": strings.Replace(src, "\n  version: v1\n", "\n  version: [\n", 1),
		"a duplicate top-level key":            src + "\nopenapi: 3.1.0\n",
		"a second document":                    src + "\n---\nopenapi: 3.1.0\npaths: {}\n",
	} {
		if _, err := parseOpenAPI([]byte(doc)); err == nil {
			t.Errorf("parseOpenAPI accepts api.v1.yaml with %s", what)
		}
	}
	quoted := `openapi: 3.1.0
paths:
  /v1/x:
    get:
      responses:
        '200': {description: d, content: {application/json: {schema: {"$ref": './common.v1.json#/$defs/no_such_def'}}}}
`
	root, err := parseOpenAPI([]byte(quoted))
	if err != nil {
		t.Fatalf("parseOpenAPI rejects a valid document: %v", err)
	}
	refs := refsOf(root)
	if len(refs) != 1 || refs[0].key != "faro/common.v1#/$defs/no_such_def" || !refs[0].body {
		t.Fatalf("quoted \"$ref\" not found as one body ref: %+v", refs)
	}
	if _, err := resolveKey(loadSchemas(t), refs[0].key); err == nil {
		t.Error("a dangling $ref resolves")
	}
	if ops := operationsOf(root); !slices.Equal(ops, []string{"GET /v1/x"}) {
		t.Errorf("operations = %v, want [GET /v1/x]", ops)
	}
}
