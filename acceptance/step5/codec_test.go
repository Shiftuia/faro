package step5_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/Shiftuia/faro/store"
)

// An equivalent local formatter would pass the value tests. In a child build,
// make just CanonicalTS reject one otherwise valid wire spelling. Each real
// query must now reject that spelling in each of its timestamp positions.
func TestSoleTimestampCodec(t *testing.T) {
	const probe = "2026-11-26T00:00:00Z"
	const env = "FARO_STEP5_CODEC_OVERLAY"
	if os.Getenv(env) == "active" {
		rejectTimestampArguments(t, probe)
		return
	}
	fn := runtime.FuncForPC(reflect.ValueOf(store.CanonicalTS).Pointer())
	path, _ := fn.FileLine(fn.Entry())
	path, err := filepath.Abs(filepath.Join("../../store", filepath.Base(path)))
	check(t, err)
	source := string(readFile(t, path))
	pos := token.NewFileSet()
	file, err := parser.ParseFile(pos, path, source, 0)
	check(t, err)
	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Recv != nil || f.Name.Name != "CanonicalTS" {
			continue
		}
		param := f.Type.Params.List[0].Names[0].Name
		at := pos.Position(f.Body.Lbrace).Offset + 1
		prologue := "\nif " + param + " == \"" + probe + "\" { " + param + " = \"invalid\" }\n"
		dir := t.TempDir()
		copyPath := filepath.Join(dir, "codec.go")
		writeFile(t, copyPath, source[:at]+prologue+source[at:])
		overlay, err := json.Marshal(map[string]any{"Replace": map[string]string{path: copyPath}})
		check(t, err)
		overlayPath := filepath.Join(dir, "overlay.json")
		writeFile(t, overlayPath, string(overlay))
		cmd := osexec.CommandContext(t.Context(), "go", "test", "-count=1", "-overlay", overlayPath, "-run", "^TestSoleTimestampCodec$", ".")
		cmd.Env = append(os.Environ(), env+"=active")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("codec bypass probe: %v\n%s", err, out)
		}
		return
	}
	t.Fatal("cannot instrument store.CanonicalTS")
}
