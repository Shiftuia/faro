package kfix_test

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
	"unicode/utf8"
)

// wrapCols is the width a refilled comment keeps. Untouched go-jsonschema comments wrap at 80 columns of text after
// the "// " prefix, so a line up to wideCols wide may be original; only wider ones are a defect.
const (
	wrapCols = 80
	wideCols = 83
)

// docGroups returns every doc comment group of the file together with the line its declaration starts on.
func docGroups(fset *token.FileSet, file *ast.File) map[*ast.CommentGroup]int {
	out := map[*ast.CommentGroup]int{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GenDecl:
			if x.Doc != nil {
				out[x.Doc] = fset.Position(x.Pos()).Line
			}
		case *ast.TypeSpec:
			if x.Doc != nil {
				out[x.Doc] = fset.Position(x.Pos()).Line
			}
		case *ast.ValueSpec:
			if x.Doc != nil {
				out[x.Doc] = fset.Position(x.Pos()).Line
			}
		case *ast.Field:
			if x.Doc != nil {
				out[x.Doc] = fset.Position(x.Pos()).Line
			}
		}
		return true
	})
	return out
}

// AC-7: in contract/types_gen.go every doc comment is attached to its declaration (no blank line between),
// no // line is wider than 83 columns (go-jsonschema's own limit) unless it is a single unbreakable word, and no first line is cut short
// where the next line's first word would still fit.
func TestGeneratedDocCommentsRewrapped(t *testing.T) {
	fset, file := parseSrc(t, "contract/types_gen.go")
	groups := docGroups(fset, file)
	if len(groups) < 100 {
		t.Fatalf("found only %d doc comment groups; the scan is not seeing the file", len(groups))
	}
	var detached, wide, short int
	for cg, declLine := range groups {
		// Decimal's comment is written by contractgen itself, not wrapped by go-jsonschema.
		if strings.HasPrefix(cg.Text(), "Decimal preserves") {
			continue
		}
		end := fset.Position(cg.End()).Line
		if end+1 != declLine {
			detached++
			if detached <= 5 {
				t.Errorf("doc comment ending on line %d is not directly above its declaration (line %d)", end, declLine)
			}
		}
		for i, c := range cg.List {
			if !strings.HasPrefix(c.Text, "//") {
				continue
			}
			words := strings.Fields(strings.TrimPrefix(c.Text, "//"))
			if utf8.RuneCountInString(c.Text) > wideCols && len(words) > 1 {
				wide++
				if wide <= 5 {
					t.Errorf("line %d is wider than %d columns: %s", fset.Position(c.Pos()).Line, wideCols, c.Text)
				}
			}
			if i != 0 || len(cg.List) < 2 || len(words) == 0 {
				continue
			}
			next := strings.Fields(strings.TrimPrefix(cg.List[1].Text, "//"))
			if len(next) == 0 {
				continue
			}
			if utf8.RuneCountInString(c.Text)+1+utf8.RuneCountInString(next[0]) <= wrapCols {
				short++
				if short <= 5 {
					t.Errorf("line %d is cut short; %q would still fit: %s", fset.Position(c.Pos()).Line, next[0], c.Text)
				}
			}
		}
	}
	if detached+wide+short > 0 {
		t.Errorf("totals: %d detached, %d too wide, %d short first lines", detached, wide, short)
	}
}
