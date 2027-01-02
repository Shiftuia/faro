package acceptance_test

// agent-run-work-type: a client service writes its adapter from contracts/api.v1.yaml and the schemas it names
// alone. The document must therefore carry the whole client flow as structure: intake as JSON or as multipart with
// the spec part and the input file parts, the result read, and the schemas those name with the members a client
// acts on.

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

// yamlPath follows mapping keys from node; nil when one is missing.
func yamlPath(node *yaml.Node, keys ...string) *yaml.Node {
	for _, k := range keys {
		node = mappingValue(node, k)
		if node == nil {
			return nil
		}
	}
	return node
}

// operationAt is the operation of method under path, failing when it is missing or has another operationId.
func operationAt(t *testing.T, root *yaml.Node, path, method, operationID string) *yaml.Node {
	t.Helper()
	op := yamlPath(root, "paths", path, method)
	if op == nil {
		t.Fatalf("api.v1.yaml has no %s %s", method, path)
	}
	if id := mappingValue(op, "operationId"); id == nil || id.Value != operationID {
		t.Fatalf("%s %s: operationId is not %s", method, path, operationID)
	}
	return op
}

// refValue is the $ref value below node, "" when there is none.
func refValue(node *yaml.Node) string {
	if ref := mappingValue(node, "$ref"); ref != nil {
		return ref.Value
	}
	return ""
}

// schemaObject resolves a registry key to a JSON object node, failing otherwise.
func schemaObject(t *testing.T, schemas map[string]any, key string) map[string]any {
	t.Helper()
	node, err := resolveKey(schemas, key)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	obj, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("%s is no schema object", key)
	}
	return obj
}

// textList is the strings of a JSON array node ("required", "enum").
func textList(t *testing.T, node any, what string) []string {
	t.Helper()
	list, ok := node.([]any)
	if !ok {
		t.Fatalf("%s is no array", what)
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("%s holds a non-string", what)
		}
		out = append(out, s)
	}
	return out
}

func TestOpenAPIDocumentsTheClientFlow(t *testing.T) {
	root := mustParseOpenAPI(t)
	schemas := loadSchemas(t)

	// Intake: JSON or multipart, the multipart body a spec part and the input file parts.
	create := operationAt(t, root, "/v1/tasks", "post", "createTask")
	content := yamlPath(create, "requestBody", "content")
	if got := refValue(yamlPath(content, "application/json", "schema")); got != "./task-spec.v1.json" {
		t.Errorf("createTask application/json schema = %q, want ./task-spec.v1.json", got)
	}
	multipart := yamlPath(content, "multipart/form-data")
	if multipart == nil {
		t.Fatal("createTask takes no multipart/form-data body")
	}
	if got := refValue(yamlPath(multipart, "schema", "properties", "spec")); got != "./task-spec.v1.json" {
		t.Errorf("createTask multipart spec part = %q, want ./task-spec.v1.json", got)
	}
	if yamlPath(multipart, "schema", "properties", "input") == nil {
		t.Error("createTask multipart names no input part")
	}
	if ct := yamlPath(multipart, "encoding", "spec", "contentType"); ct == nil || ct.Value != "application/json" {
		t.Error("createTask multipart spec part is not encoded as application/json")
	}
	if req := yamlPath(multipart, "schema", "required"); req == nil || len(req.Content) != 1 || req.Content[0].Value != "spec" {
		t.Error("createTask multipart does not require exactly the spec part")
	}

	// The result read and the cancel a client uses.
	result := operationAt(t, root, "/v1/tasks/{id}/result", "get", "getTaskResult")
	if got := refValue(yamlPath(result, "responses", "200", "content", "application/json", "schema")); got !=
		"./api-read.v1.json#/$defs/task_result" {
		t.Errorf("getTaskResult 200 schema = %q, want ./api-read.v1.json#/$defs/task_result", got)
	}
	if params := yamlPath(root, "paths", "/v1/tasks/{id}/result", "parameters"); params == nil || len(params.Content) != 1 ||
		refValue(params.Content[0]) != "#/components/parameters/taskId" {
		t.Error("getTaskResult does not take the taskId parameter")
	}
	operationAt(t, root, "/v1/tasks/{id}/cancel", "post", "cancelTask")

	// The schemas those name carry what a client acts on.
	spec := schemaObject(t, schemas, "faro/task-spec.v1")
	props, _ := spec["properties"].(map[string]any)
	inputs, _ := props["inputs"].(map[string]any)
	if items, _ := inputs["items"].(map[string]any); items["$ref"] != "common.v1.json#/$defs/task_input" || fmt.Sprint(inputs["maxItems"]) != "100" {
		t.Errorf("task-spec.v1 inputs = %v, want at most 100 common task_input items", inputs)
	}
	if rs, _ := props["result_schema"].(map[string]any); rs["type"] != "object" {
		t.Errorf("task-spec.v1 result_schema = %v, want an object", rs)
	}
	input := schemaObject(t, schemas, "faro/common.v1#/$defs/task_input")
	if got := textList(t, input["required"], "task_input required"); !slices.Equal(got, []string{"name", "size_bytes", "sha256"}) {
		t.Errorf("task_input requires %v", got)
	}
	size, _ := input["properties"].(map[string]any)["size_bytes"].(map[string]any)
	if fmt.Sprint(size["maximum"]) != strconv.Itoa(20<<20) {
		t.Errorf("task_input size_bytes maximum = %v, want 20 MiB", size["maximum"])
	}

	answer := schemaObject(t, schemas, "faro/api-read.v1#/$defs/task_result")
	required := textList(t, answer["required"], "task_result required")
	for _, member := range []string{"task_id", "state", "status", "final", "outcome", "output", "failure", "gate_id", "waits"} {
		if !slices.Contains(required, member) {
			t.Errorf("task_result does not require %s", member)
		}
	}
	status, _ := answer["properties"].(map[string]any)["status"].(map[string]any)
	if got := textList(t, status["enum"], "task_result status"); !slices.Equal(got,
		[]string{"queued", "running", "blocked", "succeeded", "failed", "cancelled"}) {
		t.Errorf("task_result status enum = %v", got)
	}

	codes := textList(t, schemaObject(t, schemas, "faro/api-write.v1#/$defs/error_code")["enum"], "error_code")
	if !slices.Contains(codes, "result_schema_invalid") {
		t.Error("error_code lacks result_schema_invalid")
	}
	statuses, _ := schemaObject(t, schemas, "faro/api-write.v1#/$defs/error")["x-faro-http-status"].(map[string]any)
	if fmt.Sprint(statuses["result_schema_invalid"]) != "422" {
		t.Errorf("result_schema_invalid maps to %v, want 422", statuses["result_schema_invalid"])
	}
}

// Task 75832: a client that picks the model finds the choosable models (listModels), the request in the spec and
// the refusals it can meet, each 422, in the document and the schemas it names.
func TestOpenAPIDocumentsTheModelRequest(t *testing.T) {
	root := mustParseOpenAPI(t)
	schemas := loadSchemas(t)

	list := operationAt(t, root, "/v1/models", "get", "listModels")
	if got := refValue(yamlPath(list, "responses", "200", "content", "application/json", "schema")); got !=
		"./api-read.v1.json#/$defs/model_list" {
		t.Errorf("listModels 200 schema = %q, want ./api-read.v1.json#/$defs/model_list", got)
	}
	entry := schemaObject(t, schemas, "faro/api-read.v1#/$defs/model_entry")
	if got := textList(t, entry["required"], "model_entry required"); !slices.Equal(got, []string{"id", "family", "label"}) {
		t.Errorf("model_entry requires %v", got)
	}

	props, _ := schemaObject(t, schemas, "faro/task-spec.v1")["properties"].(map[string]any)
	if m, _ := props["model"].(map[string]any); m["$ref"] != "common.v1.json#/$defs/model_request" {
		t.Errorf("task-spec.v1 model = %v, want common model_request", props["model"])
	}
	request := schemaObject(t, schemas, "faro/common.v1#/$defs/model_request")
	if got := textList(t, request["required"], "model_request required"); !slices.Equal(got, []string{"id"}) {
		t.Errorf("model_request requires %v", got)
	}

	codes := textList(t, schemaObject(t, schemas, "faro/api-write.v1#/$defs/error_code")["enum"], "error_code")
	statuses, _ := schemaObject(t, schemas, "faro/api-write.v1#/$defs/error")["x-faro-http-status"].(map[string]any)
	for _, code := range []string{"unknown_model", "model_unroutable"} {
		if !slices.Contains(codes, code) || fmt.Sprint(statuses[code]) != "422" {
			t.Errorf("error code %s: listed %v, status %v; want listed and 422", code, slices.Contains(codes, code), statuses[code])
		}
	}
}

// A client that gives a task an MCP server finds the registry read (listMcpServers) and the refusal of a name the
// registry does not hold, a 422, in the document and the schemas it names.
func TestOpenAPIDocumentsTheMCPRegistry(t *testing.T) {
	root := mustParseOpenAPI(t)
	schemas := loadSchemas(t)
	list := operationAt(t, root, "/v1/mcp", "get", "listMcpServers")
	if got := refValue(yamlPath(list, "responses", "200", "content", "application/json", "schema")); got !=
		"./api-read.v1.json#/$defs/mcp_list" {
		t.Errorf("listMcpServers 200 schema = %q, want ./api-read.v1.json#/$defs/mcp_list", got)
	}
	codes := textList(t, schemaObject(t, schemas, "faro/api-write.v1#/$defs/error_code")["enum"], "error_code")
	statuses, _ := schemaObject(t, schemas, "faro/api-write.v1#/$defs/error")["x-faro-http-status"].(map[string]any)
	if !slices.Contains(codes, "unknown_mcp_server") || fmt.Sprint(statuses["unknown_mcp_server"]) != "422" {
		t.Errorf("unknown_mcp_server: listed %v, status %v; want listed and 422", slices.Contains(codes, "unknown_mcp_server"), statuses["unknown_mcp_server"])
	}
}

// A client filters the task list by several labels: label and any_label are each a repeated parameter
// (label=a&label=b), bounded like the labels one task holds.
func TestOpenAPIDocumentsTheLabelFilters(t *testing.T) {
	root := mustParseOpenAPI(t)
	labels, _ := schemaObject(t, loadSchemas(t), "faro/task-spec.v1")["properties"].(map[string]any)["labels"].(map[string]any)
	params := yamlPath(operationAt(t, root, "/v1/tasks", "get", "listTasks"), "parameters")
	if params == nil {
		t.Fatal("listTasks has no parameters")
	}
	found := map[string]bool{}
	for _, p := range params.Content {
		name := mappingValue(p, "name")
		if name == nil || (name.Value != "label" && name.Value != "any_label") {
			continue
		}
		found[name.Value] = true
		for key, value := range map[string]string{"style": "form", "explode": "true"} {
			if got := yamlPath(p, key); got == nil || got.Value != value {
				t.Errorf("%s: %s is not %s", name.Value, key, value)
			}
		}
		if got := yamlPath(p, "schema", "type"); got == nil || got.Value != "array" {
			t.Errorf("%s is no array", name.Value)
		}
		if got := yamlPath(p, "schema", "maxItems"); got == nil || got.Value != fmt.Sprint(labels["maxItems"]) {
			t.Errorf("%s does not take at most %v values, a task's labels", name.Value, labels["maxItems"])
		}
		if got := refValue(yamlPath(p, "schema", "items")); got != "./common.v1.json#/$defs/task_label" {
			t.Errorf("%s items = %q, want common task_label", name.Value, got)
		}
	}
	if !found["label"] || !found["any_label"] {
		t.Errorf("listTasks label filters = %v, want label and any_label", found)
	}
}
