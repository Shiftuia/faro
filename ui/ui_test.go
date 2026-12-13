package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// noReads is a /v1 handler that counts the reads it is asked for and refuses
// each.
type noReads struct{ n atomic.Int32 }

func (h *noReads) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	h.n.Add(1)
	w.WriteHeader(http.StatusInternalServerError)
}

func serve(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	r.Header.Set("Authorization", "Bearer any")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// guarded expects the headers every UI answer carries, refusals included.
func guarded(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if got := w.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
		t.Errorf("%s: policy %q", what, got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: Cache-Control %q, want no-store", what, got)
	}
	if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options %q, want nosniff", what, got)
	}
}

// TestUIServesStylesheet pins the stylesheet: served as CSS under the UI's
// policy, styling every circle state, the account rows, and a
// reduced-motion rule.
func TestUIServesStylesheet(t *testing.T) {
	w := serve(t, New(&noReads{}), http.MethodGet, "/ui/static/faro.css")
	if w.Code != http.StatusOK {
		t.Fatalf("GET faro.css: %d", w.Code)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Errorf("content type %q, want text/css", got)
	}
	guarded(t, "GET faro.css", w)
	css := w.Body.String()
	for _, state := range []string{"gate", "gatefail", "run", "retry", "done", "fail", "skip", "pending"} {
		if !strings.Contains(css, ".node-"+state) {
			t.Errorf("the stylesheet does not style .node-%s", state)
		}
	}
	for _, class := range []string{"#accounts .account", "#accounts .bar"} {
		if !strings.Contains(css, class) {
			t.Errorf("the stylesheet does not style %s", class)
		}
	}
	if !strings.Contains(css, "prefers-reduced-motion") {
		t.Error("the stylesheet has no reduced-motion rule")
	}
}

// TestUIUnknownPathIsNotFound pins the UI's routes: a path under /ui/ that
// names no page, fragment or asset is the 404 page under the UI's policy,
// answered without a read; a write method is refused under the same policy.
func TestUIUnknownPathIsNotFound(t *testing.T) {
	reads := &noReads{}
	h := New(reads)
	for _, path := range []string{
		"/ui/nothing-here", "/ui/tasks/", "/ui/tasks/0193a1b2-0000-7000-8000-000000000001/other",
		"/ui/live/more", "/ui/static/", "/ui/static/other.js", "/ui/static/faro.css/x",
	} {
		w := serve(t, h, http.MethodGet, path)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, w.Code)
		}
		if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Errorf("GET %s: content type %q, want the 404 page", path, got)
		}
		guarded(t, "GET "+path, w)
	}
	for _, path := range []string{"/ui/", "/ui/live", "/ui/tasks/0193a1b2-0000-7000-8000-000000000001", "/ui/static/faro.js"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			w := serve(t, h, method, path)
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d, want 405", method, path, w.Code)
			}
			guarded(t, method+" "+path, w)
		}
	}
	if n := reads.n.Load(); n != 0 {
		t.Errorf("unknown paths and refused methods made %d reads, want none", n)
	}
}

// TestUIMoneyHasOneNullableProducer pins how money text is made: exactly one
// string literal of the package's Go source holds "$", inside a function
// whose first parameter is a nullable *contract.Decimal, so no caller can
// turn an unreported cost into $0.00 on its own; no template writes "$".
func TestUIMoneyHasOneNullableProducer(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var producers []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && moneyLiteral(lit) {
					if !nullableDecimalFirst(fn) {
						t.Errorf("%s: %s writes %s but does not take a nullable *contract.Decimal first",
							fset.Position(lit.Pos()), fn.Name.Name, lit.Value)
					}
					producers = append(producers, fn.Name.Name)
				}
				return true
			})
		}
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok {
				ast.Inspect(gen, func(n ast.Node) bool {
					if lit, ok := n.(*ast.BasicLit); ok && moneyLiteral(lit) {
						t.Errorf("%s: a package-level literal holds $: %s", fset.Position(lit.Pos()), lit.Value)
					}
					return true
				})
			}
		}
	}
	if len(producers) != 1 {
		t.Errorf("money text comes from %d literals in %q, want exactly one producer", len(producers), producers)
	}
	templates, err := filepath.Glob("templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range templates {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if text := outsideActions(string(raw)); strings.Contains(text, "$") {
			t.Errorf("%s writes a dollar sign itself", name)
		}
	}
}

// outsideActions is a template's literal text: every {{...}} action, where
// "$" names a variable, left out.
func outsideActions(tmpl string) string {
	var b strings.Builder
	for {
		open := strings.Index(tmpl, "{{")
		if open < 0 {
			b.WriteString(tmpl)
			return b.String()
		}
		b.WriteString(tmpl[:open])
		end := strings.Index(tmpl[open:], "}}")
		if end < 0 {
			return b.String()
		}
		tmpl = tmpl[open+end+2:]
	}
}

// moneyLiteral reports whether lit is a string whose "$" starts an amount:
// at its end or before a digit or a verb, not a "$defs" or "{$}" path.
func moneyLiteral(lit *ast.BasicLit) bool {
	if lit.Kind != token.STRING {
		return false
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] != '$' {
			continue
		}
		if i+1 == len(value) || value[i+1] == '%' || value[i+1] >= '0' && value[i+1] <= '9' {
			return true
		}
	}
	return false
}

// nullableDecimalFirst reports whether fn's first parameter is a
// *contract.Decimal.
func nullableDecimalFirst(fn *ast.FuncDecl) bool {
	params := fn.Type.Params.List
	if len(params) == 0 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "contract" && sel.Sel.Name == "Decimal"
}
