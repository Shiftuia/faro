// Package ui renders Faro's read-only owner screen: a task list and queue
// view at /ui/ and one task's detail at /ui/tasks/{id}, over the /v1 read
// handler the caller supplies. It writes no byte the handler did not already
// answer: every datum comes from an in-process GET of /v1, strictly decoded,
// carrying the page request's context and Authorization. No JavaScript, no
// form, no write.
package ui

import (
	"embed"
	"html/template"
	"net/http"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static/faro.css
var cssFile embed.FS

// contentSecurityPolicy is sent, verbatim, with every answer this package
// gives: the screen takes no script and points at no other origin.
const contentSecurityPolicy = "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'none'; " +
	"frame-ancestors 'self'; form-action 'none'; base-uri 'none'"

// server holds the one read handler every page's data comes from, and the
// parsed templates.
type server struct {
	reads http.Handler
	tmpl  *template.Template
}

// New returns the read-only UI, serving GET /ui/, GET /ui/tasks/{id} and GET
// /ui/static/faro.css over reads, the daemon's own /v1 read handler.
func New(reads http.Handler) http.Handler {
	s := &server{reads: reads, tmpl: template.Must(template.ParseFS(templateFiles, "templates/*.html"))}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ui/", s.screen)
	mux.HandleFunc("GET /ui/tasks/{id}", s.task)
	mux.HandleFunc("GET /ui/static/faro.css", s.css)
	return mux
}

// security sets the headers every answer of this package carries.
func security(w http.ResponseWriter, contentType string) {
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("Content-Type", contentType)
}

func (s *server) css(w http.ResponseWriter, r *http.Request) {
	security(w, "text/css; charset=utf-8")
	raw, err := cssFile.ReadFile("static/faro.css")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// renderPage writes one full page at 200 with data, through the named
// template.
func (s *server) renderPage(w http.ResponseWriter, r *http.Request, name string, data any) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = s.tmpl.ExecuteTemplate(w, name, data)
}

// smallStatus answers the screen's or the task page's own gating read
// refusing the caller: a small page at that same status, with no task data.
func (s *server) smallStatus(w http.ResponseWriter, r *http.Request, status int) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = s.tmpl.ExecuteTemplate(w, "small.html", status)
}

// notFound answers an unknown or malformed task id.
func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_ = s.tmpl.ExecuteTemplate(w, "notfound.html", nil)
}
