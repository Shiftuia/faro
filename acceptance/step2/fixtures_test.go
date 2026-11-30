package acceptance_test

// Acceptance tests for specs/0002-spikes.md (AC-1..AC-7). Standard library only.

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const dir = "../../testdata/claude/"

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
		d := json.NewDecoder(strings.NewReader(line))
		if err := d.Decode(&m); err != nil || m == nil {
			t.Fatalf("%s line %d: not a JSON object: %v", name, i+1, err)
		}
		out = append(out, m)
	}
	if len(out) < 2 {
		t.Fatalf("%s: too few events", name)
	}
	return out
}

var fixtures = []string{"structured-ok.stdout.jsonl", "resume-ok.stdout.jsonl"}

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

func TestAC1StructuredOK(t *testing.T) { checkShape(t, "structured-ok.stdout.jsonl") }

func TestAC2ResumeKeepsSession(t *testing.T) {
	a := checkShape(t, "structured-ok.stdout.jsonl")
	b := checkShape(t, "resume-ok.stdout.jsonl")
	if a["session_id"] != b["session_id"] {
		t.Fatalf("session ids differ: %v vs %v", a["session_id"], b["session_id"])
	}
}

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

func TestAC4BadSchema(t *testing.T) {
	if strings.TrimSpace(read(t, dir+"bad-schema.stderr")) == "" {
		t.Fatal("bad-schema.stderr is empty")
	}
	if !strings.Contains(read(t, dir+"bad-schema.stderr"), "--json-schema") {
		t.Fatal("bad-schema.stderr does not name --json-schema")
	}
	m := read(t, dir+"MANIFEST.md")
	for _, row := range strings.Split(m, "\n") {
		if strings.Contains(row, "bad-schema.stderr") && strings.HasPrefix(row, "|") &&
			strings.Contains(row, "exits `1`") && strings.Contains(row, "stdout empty") {
			if _, err := os.Stat(dir + "bad-schema.stdout.jsonl"); err == nil {
				t.Fatal("a bad-schema stdout fixture exists, but stdout must be empty")
			}
			return
		}
	}
	t.Fatal("MANIFEST.md row for bad-schema.stderr must record exit code `1` and empty stdout")
}

func walk(v any, path string, f func(path, key string, v any)) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			f(path+"/"+k, k, c)
			walk(c, path+"/"+k, f)
		}
	case []any:
		for i, c := range x {
			walk(c, path, f)
			_ = i
		}
	}
}

func TestAC5Sanitized(t *testing.T) {
	all := append([]string{"bad-schema.stderr", "MANIFEST.md"}, fixtures...)
	for _, name := range all {
		low := strings.ToLower(read(t, dir+name))
		for _, bad := range []string{"/users/", "/home/", "shiftuia", "dmitrii", "oispov", "mcp__", "~/.claude", ".claude/projects"} {
			if strings.Contains(low, bad) && name != "MANIFEST.md" {
				t.Errorf("%s contains %q", name, bad)
			}
		}
	}
	// MANIFEST may describe the transcript rule, but no concrete user paths or names.
	for _, bad := range []string{"/users/", "/home/", "shiftuia", "dmitrii", "oispov"} {
		if strings.Contains(strings.ToLower(read(t, dir+"MANIFEST.md")), bad) {
			t.Errorf("MANIFEST.md contains %q", bad)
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

func TestAC6Manifest(t *testing.T) {
	m := read(t, dir+"MANIFEST.md")
	for _, f := range []string{"structured-ok.stdout.jsonl", "resume-ok.stdout.jsonl", "bad-schema.stderr"} {
		if _, err := os.Stat(dir + f); err != nil {
			t.Errorf("fixture %s missing", f)
		}
		if !strings.Contains(m, "`"+f+"`") {
			t.Errorf("MANIFEST.md does not list %s", f)
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if e.Name() != "MANIFEST.md" && !strings.Contains(m, e.Name()) {
			t.Errorf("fixture %s in directory is not listed in MANIFEST.md", e.Name())
		}
	}
	init := events(t, "structured-ok.stdout.jsonl")[0]
	ver, _ := init["claude_code_version"].(string)
	if ver == "" || !strings.Contains(m, ver) {
		t.Errorf("MANIFEST.md does not record the CLI version %q", ver)
	}
	if !strings.Contains(m, "projects/") || !strings.Contains(m, "<session-id>.jsonl") || !strings.Contains(m, "CLAUDE_CONFIG_DIR") {
		t.Error("MANIFEST.md does not state the transcript path rule")
	}
	idx := strings.Index(m, "Not recorded")
	if idx < 0 {
		t.Fatal("MANIFEST.md has no 'Not recorded' section")
	}
	nr := strings.ToLower(m[idx:])
	for _, w := range []string{"`limit`", "`auth`", "structured_output", "sandbox"} {
		if !strings.Contains(nr, strings.ToLower(w)) {
			t.Errorf("'Not recorded' section does not mention %s", w)
		}
	}
}

func TestAC7StatusAndDecision(t *testing.T) {
	st := read(t, "../../docs/status.md")
	found := false
	for _, row := range strings.Split(st, "\n") {
		if strings.HasPrefix(row, "| 2 |") && strings.Contains(row, "0002-spikes") {
			found = true
			low := strings.ToLower(row)
			if !strings.Contains(low, "in progress") {
				t.Errorf("status row for step 2 is not 'in progress': %s", row)
			}
			if !strings.Contains(low, "rate-limit") || !strings.Contains(low, "sandbox") {
				t.Errorf("status row for step 2 must name the open parts (rate-limit, sandbox): %s", row)
			}
		}
	}
	if !found {
		t.Fatal("no step 2 row in docs/status.md")
	}
	if strings.Contains(st, "**Step 2 (`0002-spikes`)** can run in parallel at any time; needs nothing.") {
		t.Error("docs/status.md Next still lists step 2 as not started")
	}
	d := read(t, "../../docs/decisions.md")
	i := strings.Index(d, "### D-038 ")
	if i < 0 {
		t.Fatal("D-038 missing")
	}
	sec := d[i:]
	if j := strings.Index(sec[4:], "\n### "); j >= 0 {
		sec = sec[:j+4]
	}
	if strings.Contains(sec, "- **Status:** active, pending step 2.") {
		t.Error("D-038 status is still 'active, pending step 2.'")
	}
	if !strings.Contains(sec, "- **Status:**") {
		t.Error("D-038 has no status line")
	}
}
