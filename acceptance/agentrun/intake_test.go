package agentrun_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A client-result task needs a result_schema that fits faro's agent keyword profile and its bound; every other
// schema is refused as result_schema_invalid at /result_schema, before anything is recorded, so the key stays free.
func TestAgentRunIntakeRefusesAMissingOrUnfitResultSchema(t *testing.T) {
	closed := func(props object) object {
		return object{"type": "object", "additionalProperties": false, "required": []any{}, "properties": props}
	}
	cases := map[string]func(s object){
		"missing": func(s object) { delete(s, "result_schema") },
		"pattern": func(s object) {
			s["result_schema"] = closed(object{"title": object{"type": "string", "pattern": "^[a-z]+$"}})
		},
		"oneOf": func(s object) {
			s["result_schema"] = closed(object{"title": object{"oneOf": []any{object{"type": "string"}, object{"type": "null"}}}})
		},
		"an open object": func(s object) {
			s["result_schema"] = object{"type": "object", "properties": object{"title": object{"type": "string"}}}
		},
		"an open nested object": func(s object) {
			s["result_schema"] = closed(object{"frame": object{"type": "object", "additionalProperties": true}})
		},
		"a root that is no object": func(s object) {
			s["result_schema"] = object{"type": "array", "items": object{"type": "string"}}
		},
		"over 64 KiB": func(s object) {
			schema := resultSchema()
			schema["description"] = strings.Repeat("d", 64<<10)
			s["result_schema"] = schema
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			s := spec("unfit-schema")
			edit(s)
			refused(t, f.submit(clientAToken, s, http.StatusUnprocessableEntity), "result_schema_invalid", "/result_schema")
			f.nothingRecorded("unfit-schema")
			f.created(clientAToken, spec("unfit-schema"))
		})
	}
}

// Inputs and a result schema belong to a work type whose intake takes a client result; research refuses either,
// sent as JSON or with its file, and keeps nothing.
func TestOtherWorkTypesRefuseInputsAndResultSchema(t *testing.T) {
	research := func(key string) object {
		s := example[object](t, "task-spec.research")
		s["idempotency_key"] = key
		s["repos"] = []any{}
		return s
	}
	f := newFixture(t)
	withSchema := research("research-schema")
	withSchema["result_schema"] = resultSchema()
	refused(t, f.submit(ownerToken, withSchema, http.StatusUnprocessableEntity), "option_not_allowed", "")
	f.nothingRecorded("research-schema")

	frame := file{name: "frame.png", content: []byte("\x89PNG\r\n\x1a\nframe")}
	refused(t, f.submit(ownerToken, research("research-inputs"), http.StatusUnprocessableEntity, frame), "option_not_allowed", "")
	f.nothingRecorded("research-inputs")
	f.created(ownerToken, research("research-inputs"))
}

// pattern is a deterministic byte stream of n bytes that is never held whole: its reads fill the caller's buffer.
type pattern struct {
	n, off int64
	seed   byte
}

func (p *pattern) Read(b []byte) (int, error) {
	if p.off >= p.n {
		return 0, io.EOF
	}
	if rest := p.n - p.off; int64(len(b)) > rest {
		b = b[:rest]
	}
	for i := range b {
		b[i] = byte(p.off+int64(i))*31 + p.seed
	}
	p.off += int64(len(b))
	return len(b), nil
}

// generated is a large input file: its manifest entry, computed by streaming, and a fresh reader of its bytes.
type generated struct {
	name string
	size int64
	seed byte
}

func (g generated) reader() io.Reader { return &pattern{n: g.size, seed: g.seed} }

func (g generated) entry(t testing.TB) object {
	t.Helper()
	h := sha256.New()
	_, err := io.Copy(h, g.reader())
	must(t, err)
	return object{"name": g.name, "size_bytes": g.size, "sha256": hex.EncodeToString(h.Sum(nil))}
}

// submitGenerated posts a spec naming files, followed by their parts, under the client's token.
func (f *fixture) submitGenerated(s object, status int, files ...generated) object {
	f.t.Helper()
	entries := []any{}
	parts := []part{{}}
	for _, g := range files {
		entries = append(entries, g.entry(f.t))
		parts = append(parts, part{field: "input", filename: g.name, body: g.reader()})
	}
	s["inputs"] = entries
	parts[0] = specPart(f.t, s)
	body, contentType := multipartBody(parts...)
	return f.post("/v1/tasks", clientAToken, contentType, body, status)
}

// The manifest's bounds: at most 100 files, each at most 20 MiB, 25 MiB together, unique well-formed names. Each
// case sends parts that agree with the manifest, so only the bound refuses it.
func TestAgentRunIntakeBoundsInputs(t *testing.T) {
	small := func(name string) file { return file{name: name, content: []byte("frame " + name)} }
	t.Run("101 files", func(t *testing.T) {
		f := newFixture(t)
		var files []file
		for i := range 101 {
			files = append(files, small("frame-"+strconv.Itoa(i)+".txt"))
		}
		refused(t, f.submit(clientAToken, spec("bounds"), http.StatusUnprocessableEntity, files...), "schema_invalid", "/inputs")
		f.nothingRecorded("bounds")
		f.created(clientAToken, spec("bounds"), files[:100]...)
	})
	t.Run("a file over 20 MiB", func(t *testing.T) {
		f := newFixture(t)
		big := generated{name: "frame.raw", size: 20<<20 + 1, seed: 1}
		refused(t, f.submitGenerated(spec("bounds"), http.StatusUnprocessableEntity, big), "schema_invalid", "/inputs/0")
		f.nothingRecorded("bounds")
	})
	t.Run("over 25 MiB together", func(t *testing.T) {
		f := newFixture(t)
		a := generated{name: "a.raw", size: 13 << 20, seed: 2}
		b := generated{name: "b.raw", size: 12<<20 + 1, seed: 3}
		refused(t, f.submitGenerated(spec("bounds"), http.StatusUnprocessableEntity, a, b), "schema_invalid", "/inputs")
		f.nothingRecorded("bounds")
	})
	t.Run("25 MiB together", func(t *testing.T) {
		f := newFixture(t)
		a := generated{name: "a.raw", size: 13 << 20, seed: 2}
		b := generated{name: "b.raw", size: 12 << 20, seed: 3}
		f.submitGenerated(spec("bounds"), http.StatusCreated, a, b)
	})
	t.Run("a repeated name", func(t *testing.T) {
		f := newFixture(t)
		refused(t, f.submit(clientAToken, spec("bounds"), http.StatusUnprocessableEntity, small("frame.txt"),
			file{name: "frame.txt", content: []byte("other")}), "schema_invalid", "/inputs/1")
		f.nothingRecorded("bounds")
	})
	for _, name := range []string{"../frame.txt", ".hidden", "a b.txt", "dir/frame.txt", "frame\\x.txt", "kép.png"} {
		t.Run("the name "+name, func(t *testing.T) {
			f := newFixture(t)
			refused(t, f.submit(clientAToken, spec("bounds"), http.StatusUnprocessableEntity, small(name)), "schema_invalid", "/inputs/0")
			f.nothingRecorded("bounds")
			if _, err := os.Lstat(filepath.Join(filepath.Dir(f.runRoot), "frame.txt")); err == nil {
				t.Fatal("a refused name wrote outside the run root")
			}
		})
	}
}

// Each part must be the manifest's entry at its place: its form name, filename, length and digest; a missing or
// extra part refuses the request too, and no part's bytes are kept.
func TestAgentRunIntakeRefusesPartsThatDisagreeWithTheManifest(t *testing.T) {
	frame := file{name: "frame.png", content: []byte("\x89PNG\r\n\x1a\n\x00\x01frame")}
	notes := file{name: "notes.txt", content: []byte("Dusk, harbour, two boats.\n")}
	cases := map[string]struct {
		parts []part
		at    string
	}{
		"other bytes of the same length": {[]part{inputPart(frame), inputPart(file{name: notes.name,
			content: []byte(strings.ToUpper(string(notes.content)))})}, "/inputs/1"},
		"a shorter file":     {[]part{inputPart(frame), inputPart(file{name: notes.name, content: notes.content[:5]})}, "/inputs/1"},
		"a longer file":      {[]part{inputPart(file{name: frame.name, content: append(slices.Clone(frame.content), 'x')}), inputPart(notes)}, "/inputs/0"},
		"another filename":   {[]part{inputPart(file{name: "cover.png", content: frame.content}), inputPart(notes)}, "/inputs/0"},
		"the parts swapped":  {[]part{inputPart(notes), inputPart(frame)}, "/inputs/0"},
		"a missing part":     {[]part{inputPart(frame)}, "/inputs/1"},
		"an extra part":      {[]part{inputPart(frame), inputPart(notes), inputPart(file{name: "extra.txt", content: []byte("x")})}, "/inputs"},
		"another form name":  {[]part{inputPart(frame), {field: "file", filename: notes.name, body: bytes.NewReader(notes.content)}}, "/inputs/1"},
		"no filename at all": {[]part{inputPart(frame), {field: "input", body: bytes.NewReader(notes.content)}}, "/inputs/1"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			parts := append([]part{specPart(t, withFiles(spec("mismatch"), frame, notes))}, c.parts...)
			body, contentType := multipartBody(parts...)
			refused(t, f.post("/v1/tasks", clientAToken, contentType, body, http.StatusUnprocessableEntity), "schema_invalid", c.at)
			f.nothingRecorded("mismatch")
		})
	}
}

// A created task's files are on disk under the run root, read-only and byte for byte, and only their manifest is
// in the database; a spec without files is plain JSON.
func TestAgentRunIntakeStoresInputFilesOnDisk(t *testing.T) {
	f := newFixture(t)
	binary := make([]byte, 0, 4096)
	for i := range 4096 {
		binary = append(binary, byte(i*7))
	}
	frame := file{name: "cover-frame.png", content: binary}
	marker := "Unique-input-marker-6b1f0c: the harbour at dusk, two boats, one gull."
	notes := file{name: "notes_v2.txt", content: []byte(marker + "\n")}
	task := f.created(clientAToken, spec("stored"), frame, notes)

	dir := filepath.Join(f.runRoot, "inputs", hexOf(task))
	info, err := os.Stat(dir)
	must(t, err)
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("input dir mode %v is open to others", info.Mode().Perm())
	}
	for _, in := range []file{frame, notes} {
		path := filepath.Join(dir, in.name)
		got, err := os.ReadFile(path)
		must(t, err)
		if !bytes.Equal(got, in.content) {
			t.Errorf("%s holds other bytes", in.name)
		}
		info, err := os.Lstat(path)
		must(t, err)
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s mode %v, want a read-only regular file", in.name, info.Mode())
		}
	}
	if files := f.storedFiles(); len(files) != 2 {
		t.Errorf("the run root holds %v, want the two input files alone", files)
	}

	want(t, "stored manifest", string(encoded(t, taskSpec(t, f, task)["inputs"])),
		string(encoded(t, []any{frame.entry(), notes.entry()})))
	// Only the manifest is recorded: the database's files never hold a file's bytes.
	_, err = f.db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)")
	must(t, err)
	for _, suffix := range []string{"", "-wal"} {
		raw, err := os.ReadFile(f.dbPath + suffix)
		if os.IsNotExist(err) {
			continue
		}
		must(t, err)
		if bytes.Contains(raw, []byte(marker)) {
			t.Errorf("faro.db%s holds an input file's bytes", suffix)
		}
	}

	f.created(clientAToken, spec("no-files"))
}

// taskSpec is the spec stored on a task.
func taskSpec(t *testing.T, f *fixture, task contract.UUID) object {
	t.Helper()
	var out object
	must(t, json.Unmarshal([]byte(scalar[string](t, f.peer, "SELECT spec_json FROM tasks WHERE id=?", task)), &out))
	return out
}

func contractID(reply object) contract.UUID { return contract.UUID(reply["task_id"].(string)) }

// Intake streams the files to disk: submitting 24 MiB from readers never held whole allocates less than what it
// received, where buffering the body or a file would allocate at least its size.
func TestAgentRunIntakeStreamsInputs(t *testing.T) {
	f := newFixture(t)
	files := []generated{{"a.raw", 8 << 20, 4}, {"b.raw", 8 << 20, 5}, {"c.raw", 8 << 20, 6}}
	s := spec("streamed")
	entries := []any{}
	for _, g := range files {
		entries = append(entries, g.entry(t))
	}
	s["inputs"] = entries
	parts := []part{specPart(t, s)}
	for _, g := range files {
		parts = append(parts, part{field: "input", filename: g.name, body: g.reader()})
	}
	body, contentType := multipartBody(parts...)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	reply := f.post("/v1/tasks", clientAToken, contentType, body, http.StatusCreated)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 24<<20 {
		t.Errorf("intake of 24 MiB allocated %d bytes", allocated)
	}

	dir := filepath.Join(f.runRoot, "inputs", hexOf(contractID(reply)))
	for i, g := range files {
		h := sha256.New()
		in, err := os.Open(filepath.Join(dir, g.name))
		must(t, err)
		n, err := io.Copy(h, in)
		must(t, err)
		must(t, in.Close())
		e := entries[i].(object)
		if n != g.size || hex.EncodeToString(h.Sum(nil)) != e["sha256"] {
			t.Errorf("%s stored %d bytes with another digest", g.name, n)
		}
	}
}

// A resubmit of the same key and bytes answers with the first task and keeps one copy of its files; another
// schema or another file's bytes under that key conflict; another client's key is its own.
func TestAgentRunResubmitWithTheSameKeyIsIdempotent(t *testing.T) {
	f := newFixture(t)
	frame := file{name: "frame.png", content: []byte("\x89PNG frame one")}
	first := f.submit(clientAToken, spec("again"), http.StatusCreated, frame)
	repeat := f.submit(clientAToken, spec("again"), http.StatusOK, frame)
	want(t, "repeat task", repeat["task_id"], first["task_id"])
	want(t, "repeat created", repeat["created"], any(false))
	want(t, "repeat digest", repeat["submit_sha256"], first["submit_sha256"])
	want(t, "tasks", f.count("SELECT 1 FROM tasks"), 1)
	if files := f.storedFiles(); !slices.Equal(files, []string{"inputs/" + hexOf(contractID(first)) + "/frame.png"}) {
		t.Errorf("after the repeat the run root holds %v", files)
	}

	other := spec("again")
	other["result_schema"].(object)["required"] = []any{"title"}
	refused(t, f.submit(clientAToken, other, http.StatusConflict), "idempotency_conflict", "")
	refused(t, f.submit(clientAToken, spec("again"), http.StatusConflict,
		file{name: "frame.png", content: []byte("\x89PNG frame two")}), "idempotency_conflict", "")
	want(t, "tasks after conflicts", f.count("SELECT 1 FROM tasks"), 1)
	if files := f.storedFiles(); len(files) != 1 {
		t.Errorf("after the conflicts the run root holds %v", files)
	}

	theirs := f.submit(clientBToken, spec("again"), http.StatusCreated, frame)
	if theirs["task_id"] == first["task_id"] {
		t.Error("another client's key answered with the first client's task")
	}
}
