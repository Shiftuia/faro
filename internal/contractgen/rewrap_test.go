package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"
	"unicode/utf8"
)

// rewrapDoc parses src, refills the doc comment of its one type declaration and prints the file again.
func rewrapDoc(t *testing.T, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	rewrapComment(file.Decls[0].(*ast.GenDecl).Doc)
	var out bytes.Buffer
	if err := printer.Fprint(&out, fset, file); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

// A comment whose first line was cut short where a marker stood is refilled to the wrap width: no line is wider
// than it, no line ends where the next word would still fit, a blank // line stays a paragraph break, and the
// group stays directly above its declaration.
func TestRewrapRefillsACommentCutShortByAStrippedMarker(t *testing.T) {
	lines := rewrapDoc(t, `package p

// Short.
// The rest of a generated description that is long enough to need the room the first line has again, so it
// refills into fewer lines.
//
// A second paragraph.
type T struct{}
`)
	want := []string{
		"package p",
		"",
		"// Short. The rest of a generated description that is long enough to need the",
		"// room the first line has again, so it refills into fewer lines.",
		"//",
		"// A second paragraph.",
		"type T struct{}",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rewrapped file:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for i, l := range lines[2:4] {
		next := strings.Fields(strings.TrimPrefix(lines[3+i], "//"))
		if utf8.RuneCountInString(l) > commentWrap {
			t.Errorf("line %q is wider than %d", l, commentWrap)
		}
		if len(next) > 0 && utf8.RuneCountInString(l)+1+utf8.RuneCountInString(next[0]) <= commentWrap {
			t.Errorf("line %q is cut short; %q would fit", l, next[0])
		}
	}
}

// A list is left exactly as written, since refilling would flatten it.
func TestRewrapLeavesAListAlone(t *testing.T) {
	src := "package p\n\n// Values:\n// - one\n// - two\ntype T struct{}\n"
	if got := strings.Join(rewrapDoc(t, src), "\n"); got != strings.TrimSpace(src) {
		t.Errorf("rewrapped a list into:\n%s", got)
	}
}
