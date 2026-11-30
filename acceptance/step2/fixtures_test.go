package acceptance_test

// Acceptance tests for step 2. Standard library only.

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode"
)

const dir = "../../testdata/claude/"

const readme = "README.md"

const sentinelSession = "00000000-0000-4000-8000-0000000000a1"

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func events(t *testing.T, name string) []map[string]any {
	t.Helper()
	raw := read(t, dir+name)
	if !strings.HasSuffix(raw, "\n") {
		t.Fatalf("%s: must end with a newline", name)
	}
	var out []map[string]any
	for i, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			t.Fatalf("%s line %d: empty line", name, i+1)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil || m == nil {
			t.Fatalf("%s line %d: not a JSON object: %v", name, i+1, err)
		}
		out = append(out, m)
	}
	if len(out) < 2 {
		t.Fatalf("%s: too few events", name)
	}
	return out
}

// fixtures are the successful Part 1 runs that pass the shape check.
var fixtures = []string{"structured-ok.stdout.jsonl", "resume-ok.stdout.jsonl", "tool-use-ok.stdout.jsonl"}

// part1Fixtures also includes the two streams without a terminal result.
var part1Fixtures = append(append([]string{}, fixtures...), "killed.stdout.jsonl", "truncated.stdout.jsonl")

// checkShape asserts the AC-1 shape and returns the result event.
func checkShape(t *testing.T, name string) map[string]any {
	t.Helper()
	ev := events(t, name)
	first, last := ev[0], ev[len(ev)-1]
	if first["type"] != "system" || first["subtype"] != "init" {
		t.Fatalf("%s: first event is %v/%v, want system/init", name, first["type"], first["subtype"])
	}
	sid, _ := first["session_id"].(string)
	if sid == "" {
		t.Fatalf("%s: init has no session_id", name)
	}
	if last["type"] != "result" || last["subtype"] != "success" || last["is_error"] != false {
		t.Fatalf("%s: last event is not a successful result: %v/%v/%v", name, last["type"], last["subtype"], last["is_error"])
	}
	if _, ok := last["structured_output"].(map[string]any); !ok {
		t.Fatalf("%s: structured_output is not an object", name)
	}
	if _, ok := last["usage"].(map[string]any); !ok {
		t.Fatalf("%s: usage missing", name)
	}
	if _, ok := last["total_cost_usd"].(float64); !ok {
		t.Fatalf("%s: total_cost_usd is not a number", name)
	}
	if last["session_id"] != sid {
		t.Fatalf("%s: result session_id %v != init %q", name, last["session_id"], sid)
	}
	return last
}

// AC-1: the structured-ok stream has the init-to-success-result shape.
func TestAC1StructuredOK(t *testing.T) { checkShape(t, "structured-ok.stdout.jsonl") }

// AC-2: a resumed run keeps the session id.
func TestAC2ResumeKeepsSession(t *testing.T) {
	a := checkShape(t, "structured-ok.stdout.jsonl")
	b := checkShape(t, "resume-ok.stdout.jsonl")
	if a["session_id"] != b["session_id"] {
		t.Fatalf("session ids differ: %v vs %v", a["session_id"], b["session_id"])
	}
}

// AC-3: the result text equals structured_output.
func TestAC3ResultEqualsStructuredOutput(t *testing.T) {
	for _, name := range fixtures {
		last := checkShape(t, name)
		text, ok := last["result"].(string)
		if !ok {
			t.Fatalf("%s: result is not a string", name)
		}
		var fromText, fromStruct bytes.Buffer
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatalf("%s: result is not JSON: %v", name, err)
		}
		a, _ := json.Marshal(v)
		fromText.Write(a)
		b, _ := json.Marshal(last["structured_output"])
		fromStruct.Write(b)
		if fromText.String() != fromStruct.String() {
			t.Fatalf("%s: result %s != structured_output %s", name, fromText.String(), fromStruct.String())
		}
	}
}

// AC-4: an invalid wire schema fails on stderr with an empty stdout.
func TestAC4BadSchema(t *testing.T) {
	if strings.TrimSpace(read(t, dir+"bad-schema.stderr")) == "" {
		t.Fatal("bad-schema.stderr is empty")
	}
	if !strings.Contains(read(t, dir+"bad-schema.stderr"), "--json-schema") {
		t.Fatal("bad-schema.stderr does not name --json-schema")
	}
	if _, err := os.Stat(dir + "bad-schema.stdout.jsonl"); err == nil {
		t.Fatal("a bad-schema stdout fixture exists, but stdout must be empty")
	}
	for _, want := range []string{"bad-schema.stderr", "exits `1`", "stdout is empty"} {
		if !strings.Contains(read(t, readme), want) {
			t.Errorf("README.md must record %q for the bad-schema fixture", want)
		}
	}
}

// hasOatToken reports a whole word "oat" or an "oat" plus digits token, the
// shape of an OAuth token prefix, without matching words like "float".
func hasOatToken(text string) bool {
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if w == "oat" || (strings.HasPrefix(w, "oat") && strings.TrimLeft(w[3:], "0123456789") == "") {
			return true
		}
	}
	return false
}

// AC-5: fixtures and README carry no machine, user or credential material.
func TestAC5Sanitized(t *testing.T) {
	leaks := []string{"/users/", "/home/", "/tmp/", "shiftuia", "dmitrii", "oispov", "osipov", "bdrk", "litellm", "epam", "@", "sk-", "faro-spike", "/private", "/var/folders", "bedrock"}
	for _, name := range append([]string{"bad-schema.stderr"}, part1Fixtures...) {
		raw := read(t, dir+name)
		low := strings.ToLower(raw)
		if hasOatToken(raw) {
			t.Errorf("%s contains an oat token", name)
		}
		for _, bad := range append([]string{"mcp__", "~/.claude", ".claude/projects"}, leaks...) {
			if strings.Contains(low, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
		// Every socket path must sit under /work.
		for rest, off := raw, 0; ; {
			i := strings.Index(rest, ".sock")
			if i < 0 {
				break
			}
			start := strings.LastIndexAny(raw[:off+i], "\"\n ") + 1
			if p := raw[start : off+i+5]; !strings.HasPrefix(p, "/work/") {
				t.Errorf("%s: socket path %q is outside /work", name, p)
			}
			rest, off = rest[i+5:], off+i+5
		}
	}
	// The README may describe the transcript rule, but no concrete user paths or names.
	if hasOatToken(read(t, readme)) {
		t.Error("README.md contains an oat token")
	}
	// The README may mention the word "proxy"; nothing else on the list.
	for _, bad := range leaks {
		if strings.Contains(strings.ToLower(read(t, readme)), bad) {
			t.Errorf("README.md contains %q", bad)
		}
	}
	for _, name := range fixtures {
		ev := events(t, name)
		for _, e := range ev {
			if s, ok := e["session_id"]; ok && s != sentinelSession {
				t.Errorf("%s: session_id %v is not the sentinel", name, s)
			}
			if e["type"] == "system" && e["subtype"] == "init" {
				for _, k := range []string{"tools", "mcp_servers", "slash_commands", "skills", "agents", "plugins"} {
					l, ok := e[k].([]any)
					if !ok || len(l) != 0 {
						t.Errorf("%s: init.%s must be an empty array, got %v", name, k, e[k])
					}
				}
				if e["cwd"] != "/work" {
					t.Errorf("%s: init.cwd = %v, want /work", name, e["cwd"])
				}
			}
		}
	}
}

// section returns the heading and body of one level-two Markdown section.
func section(t *testing.T, doc, heading string) (string, string) {
	t.Helper()
	for _, section := range strings.Split("\n"+doc, "\n## ")[1:] {
		title, body, _ := strings.Cut(section, "\n")
		if title == heading || strings.HasPrefix(title, heading+" (") {
			return title, body
		}
	}
	t.Fatalf("missing %q section", heading)
	return "", ""
}

// AC-6: the README lists every fixture and records provenance and gaps.
func TestAC6Readme(t *testing.T) {
	m := read(t, readme)
	if n := strings.Count(m, "\n"); n > 60 {
		t.Errorf("README.md has %d lines, want at most 60", n)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) == 0 {
		t.Fatal("testdata/claude is empty")
	}
	for _, e := range ents {
		if !strings.Contains(m, "`"+e.Name()+"`") {
			t.Errorf("README.md does not list fixture %s", e.Name())
		}
	}
	init := events(t, "structured-ok.stdout.jsonl")[0]
	ver, _ := init["claude_code_version"].(string)
	if ver == "" || !strings.Contains(m, ver) {
		t.Errorf("README.md does not record the CLI version %q", ver)
	}
	low := strings.ToLower(m)
	if !strings.Contains(low, "total_cost_usd") || !strings.Contains(low, "cumulative") {
		t.Error("README.md does not state that total_cost_usd is cumulative across a resume")
	}
	for _, w := range []string{"sigkill", "137", "derived", "not a real", "unverified", "--session-id", "--resume", "--json-schema"} {
		if !strings.Contains(low, w) {
			t.Errorf("README.md does not mention %q", w)
		}
	}
	title, part2 := section(t, m, "Part 2")
	if !strings.Contains(title, "`claude` 2.1.332") {
		t.Error("README.md Part 2 heading must record Claude CLI 2.1.332")
	}
	provenance := make(map[string]string)
	for _, row := range strings.Split(part2, "\n") {
		file, description, ok := strings.Cut(row, "` | ")
		if !ok || !strings.HasPrefix(file, "| `") {
			continue
		}
		label, _, _ := strings.Cut(description, ":")
		label, _, _ = strings.Cut(label, " (")
		provenance[strings.TrimPrefix(file, "| `")] = label
	}
	for _, want := range []struct{ file, label string }{
		{"sigterm.stdout.jsonl", "real"},
		{"sigint.stdout.jsonl", "real"},
		{"auth-401.stdout.jsonl", "real"},
		{"impossible-schema-ok.stdout.jsonl", "real"},
		{"malformed-midstream.stdout.jsonl", "derived"},
		{"v1-five-hour-429.stdout.jsonl", "from-v1-log"},
		{"v1-auth-403-cloudflare.stdout.jsonl", "from-v1-log"},
		{"v1-org-disabled-403.stdout.jsonl", "from-v1-log"},
		{"v1-seven-day-warning-ok.stdout.jsonl", "from-v1-log"},
	} {
		if got := provenance[want.file]; got != want.label {
			t.Errorf("README.md Part 2 provenance for %s = %q, want %q", want.file, got, want.label)
		}
	}
	part2 = strings.Join(strings.Fields(strings.ReplaceAll(part2, "`", "")), " ")
	if !strings.Contains(part2, "success is is_error: false with structured_output, never the subtype or exit status alone") {
		t.Error("README.md Part 2 must define success by is_error: false and structured_output and rule out subtype or exit status alone")
	}
	_, nr := section(t, m, "Not recorded")
	nr = strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(nr, "`", ""))), " ")
	if !strings.Contains(nr, "invalid structured_output from the cli") || !strings.Contains(nr, "the cli enforces the schema itself") {
		t.Error("README.md Not recorded must explain that the CLI enforces the structured_output schema itself")
	}
}

// AC-7: Step 2 has landed and is absent from the Next list.
func TestAC7StatusNext(t *testing.T) {
	_, plan := section(t, read(t, "../../docs/SPEC.md"), "Delivery plan")
	var stepLanded bool
	for _, row := range strings.Split(plan, "\n") {
		if strings.HasPrefix(row, "| 2 ") {
			stepLanded = strings.HasSuffix(row, "| landed |")
			break
		}
	}
	if !stepLanded {
		t.Error("docs/SPEC.md Delivery plan must record step 2 as landed")
	}
	_, next := section(t, read(t, "../../docs/status.md"), "Next")
	for _, row := range strings.Split(next, "\n") {
		item := strings.TrimLeft(strings.ToLower(row), "0123456789. *\t-")
		words := strings.Fields(item)
		if len(words) >= 2 && words[0] == "step" && strings.TrimRight(words[1], "*:.") == "2" {
			t.Error("docs/status.md Next still lists step 2")
		}
	}
}

// rawLines splits a stream into newline-terminated lines and a trailing
// unterminated tail (empty when the stream ends with a newline).
func rawLines(raw string) (lines []string, tail string) {
	parts := strings.Split(raw, "\n")
	return parts[:len(parts)-1], parts[len(parts)-1]
}

// classify is a specification of the expected classification, not evidence
// about how the step 9 runner behaves. It returns "success" only when the last complete line
// is a successful result carrying structured_output, else "protocol_error".
func classify(raw string) string {
	lines, _ := rawLines(raw)
	if len(lines) == 0 {
		return "protocol_error"
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		return "protocol_error"
	}
	if m["type"] != "result" || m["is_error"] != false {
		return "protocol_error"
	}
	if so, ok := m["structured_output"].(map[string]any); !ok || so == nil {
		return "protocol_error"
	}
	return "success"
}

// mutate rewrites the last line of a stream through f; f returning false
// deletes the line.
func mutate(t *testing.T, raw string, f func(m map[string]any) bool) string {
	t.Helper()
	lines, _ := rawLines(raw)
	last := lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	var m map[string]any
	if err := json.Unmarshal([]byte(last), &m); err != nil {
		t.Fatal(err)
	}
	if f(m) {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	return strings.Join(lines, "\n") + "\n"
}

// AC-8: a tool call is paired with its result and the run still ends in a
// successful structured result.
func TestAC8ToolUse(t *testing.T) {
	name := "tool-use-ok.stdout.jsonl"
	last := checkShape(t, name)
	ev := events(t, name)
	readID := ""
	for _, e := range ev {
		if e["type"] != "assistant" {
			continue
		}
		msg, _ := e["message"].(map[string]any)
		content, _ := msg["content"].([]any)
		for _, c := range content {
			blk, _ := c.(map[string]any)
			if blk["type"] == "tool_use" && blk["name"] == "Read" && readID == "" {
				readID, _ = blk["id"].(string)
				in, _ := blk["input"].(map[string]any)
				if p, _ := in["file_path"].(string); !strings.HasPrefix(p, "/work/") {
					t.Errorf("Read path %q is not under /work/", p)
				}
			}
		}
	}
	if readID == "" {
		t.Fatal("no assistant tool_use named Read")
	}
	paired := false
	for _, e := range ev {
		if e["type"] != "user" {
			continue
		}
		msg, _ := e["message"].(map[string]any)
		content, _ := msg["content"].([]any)
		for _, c := range content {
			blk, _ := c.(map[string]any)
			if blk["type"] == "tool_result" && blk["tool_use_id"] == readID {
				paired = true
			}
		}
	}
	if !paired {
		t.Errorf("no user tool_result for Read id %q", readID)
	}
	if last["session_id"] != sentinelSession {
		t.Errorf("session_id %v is not the sentinel", last["session_id"])
	}
	if classify(read(t, dir+name)) != "success" {
		t.Error("tool-use-ok does not classify as success")
	}
}

// AC-9: a killed run has complete JSON lines, no result, and ends after a
// user or assistant event.
func TestAC9Killed(t *testing.T) {
	name := "killed.stdout.jsonl"
	ev := events(t, name)
	for _, e := range ev {
		if e["type"] == "result" {
			t.Fatal("killed stream contains a result event")
		}
	}
	if ty := ev[len(ev)-1]["type"]; ty != "user" && ty != "assistant" {
		t.Errorf("killed stream ends with %v, want user or assistant", ty)
	}
	m := read(t, readme)
	if !strings.Contains(m, "SIGKILL") || !strings.Contains(m, "137") {
		t.Error("README.md must record exit 137 (SIGKILL) for killed")
	}
}

// AC-10: the truncated stream is cut mid-line with no final newline, and the
// README says it is derived.
func TestAC10Truncated(t *testing.T) {
	raw := read(t, dir+"truncated.stdout.jsonl")
	if strings.HasSuffix(raw, "\n") {
		t.Fatal("truncated stream ends with a newline")
	}
	lines, tail := rawLines(raw)
	if len(lines) == 0 || tail == "" {
		t.Fatal("truncated stream needs complete lines and a tail")
	}
	var m map[string]any
	if json.Unmarshal([]byte(tail), &m) == nil {
		t.Error("last line is valid JSON, want a cut line")
	}
	for i, l := range lines {
		if json.Unmarshal([]byte(l), &m) != nil {
			t.Errorf("line %d is not valid JSON", i+1)
		}
	}
	low := strings.ToLower(read(t, readme))
	if !strings.Contains(low, "derived") || !strings.Contains(low, "not a real") {
		t.Error("README.md must say truncated is derived, not a real CLI output")
	}
}

// AC-11: only a complete successful structured result classifies as success;
// every other stream, real or mutated, is a protocol error.
func TestAC11Classifier(t *testing.T) {
	for _, name := range fixtures {
		raw := read(t, dir+name)
		if got := classify(raw); got != "success" {
			t.Errorf("%s: classify = %s, want success", name, got)
		}
		cases := map[string]func(map[string]any) bool{
			"result deleted":  func(map[string]any) bool { return false },
			"is_error true":   func(m map[string]any) bool { m["is_error"] = true; return true },
			"no structured":   func(m map[string]any) bool { delete(m, "structured_output"); return true },
			"null structured": func(m map[string]any) bool { m["structured_output"] = nil; return true },
			"not a result":    func(m map[string]any) bool { m["type"] = "assistant"; return true },
		}
		for label, f := range cases {
			if got := classify(mutate(t, raw, f)); got != "protocol_error" {
				t.Errorf("%s/%s: classify = %s, want protocol_error", name, label, got)
			}
		}
		differentSubtype := mutate(t, raw, func(m map[string]any) bool {
			m["subtype"] = "error_during_execution"
			return true
		})
		if got := classify(differentSubtype); got != "success" {
			t.Errorf("%s: classify with a different result subtype = %s, want success", name, got)
		}
		if got := classify(strings.TrimSuffix(raw, "\n")); got != "protocol_error" && strings.Count(raw, "\n") > 1 {
			// Dropping the final newline makes the result line incomplete.
			t.Errorf("%s: unterminated result line classified %s", name, got)
		}
	}
	for _, name := range []string{
		"killed.stdout.jsonl", "truncated.stdout.jsonl",
		"sigint.stdout.jsonl", "sigterm.stdout.jsonl", "auth-401.stdout.jsonl",
	} {
		if got := classify(read(t, dir+name)); got != "protocol_error" {
			t.Errorf("%s: classify = %s, want protocol_error", name, got)
		}
	}
}

// aliasWalk visits every string with its key and the enclosing object.
func aliasWalk(v any, key string, parent map[string]any, f func(key, s string, parent map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			aliasWalk(c, k, x, f)
		}
	case []any:
		for _, c := range x {
			aliasWalk(c, key, parent, f)
		}
	case string:
		f(key, x, parent)
	}
}

// AC-12: sanitizer aliases appear only where they belong: message ids on a
// message object, tool ids as tool_use ids, tool_use_id references or
// result-meta ids.
func TestAC12NoWrongAliasing(t *testing.T) {
	for _, name := range part1Fixtures {
		raw := read(t, dir+name)
		lines, _ := rawLines(raw)
		for i, l := range lines {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("%s line %d: %v", name, i+1, err)
			}
			aliasWalk(m, "", nil, func(key, s string, parent map[string]any) {
				msgOK := key == "id" && parent["type"] == "message" && strings.HasPrefix(s, "msg_fixture_")
				if strings.Contains(s, "msg_fixture") && !msgOK {
					t.Errorf("%s line %d: %q under key %q is not a message id", name, i+1, s, key)
				}
				toolID := key == "id" && (parent["type"] == "tool_use" || parent["permission_decision"] != nil)
				toolOK := toolID || key == "tool_use_id"
				if strings.Contains(s, "toolu_fixture") && !toolOK {
					t.Errorf("%s line %d: %q under key %q is not a tool id", name, i+1, s, key)
				}
			})
		}
	}
}
