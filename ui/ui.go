// Package ui renders Faro's read-only owner screen: a header, a counter
// strip, Now, Queue, Backlog and Finished at /ui/, and one task's detail at
// /ui/tasks/{id}, over the /v1 read handler the caller supplies. It writes
// no byte the handler did not already answer: every datum comes from an
// in-process GET of /v1, strictly decoded, carrying the page request's
// context and Authorization. The screen and a task page each have one live
// fragment, served at the same path with /live appended, and one
// first-party script, static/faro.js, that refetches it, sorts and filters
// the tables and appends /ui/finished's pages. The served HTML holds no form
// and no button, and nothing writes.
package ui

import (
	"embed"
	"html/template"
	"net/http"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static/faro.css static/faro.js
var staticFiles embed.FS

// contentSecurityPolicy is sent, verbatim, with every answer this package
// gives: script and fetch load from this origin only, nothing is framed
// into another origin, and no page poses as a form.
const contentSecurityPolicy = "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; " +
	"connect-src 'self'; frame-ancestors 'self'; form-action 'none'; base-uri 'none'"

// server holds the one read handler every page's data comes from, and the
// parsed templates.
type server struct {
	reads http.Handler
	tmpl  *template.Template
}

// New returns the read-only UI, serving the screen, one task's page, each
// one's live fragment and the screen's static assets over reads, the
// daemon's own /v1 read handler. Every route answers any method, so a
// write is this package's own 405, under its own headers, whether the
// caller reaches it straight or through the daemon's single mount of
// /ui/.
func New(reads http.Handler) http.Handler {
	s := &server{reads: reads, tmpl: template.Must(template.ParseFS(templateFiles, "templates/*.html"))}
	mux := http.NewServeMux()
	mux.HandleFunc("/ui/{$}", s.get(s.screen))
	mux.HandleFunc("/ui/live", s.get(s.screenLive))
	mux.HandleFunc("/ui/finished", s.get(s.finished))
	mux.HandleFunc("/ui/tasks/{id}", s.get(s.task))
	mux.HandleFunc("/ui/tasks/{id}/live", s.get(s.taskLive))
	mux.HandleFunc("/ui/work-types", s.get(s.workTypes))
	mux.HandleFunc("/ui/mcp", s.get(s.mcpServers))
	mux.HandleFunc("/ui/static/faro.css", s.get(s.asset("static/faro.css", "text/css; charset=utf-8")))
	mux.HandleFunc("/ui/static/faro.js", s.get(s.asset("static/faro.js", "text/javascript; charset=utf-8")))
	mux.HandleFunc("/ui/", s.get(s.notFound))
	return mux
}

// get answers a non-GET request with this package's 405 before h ever
// reads anything; a GET reaches h unchanged.
func (s *server) get(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			s.methodNotAllowed(w, r)
			return
		}
		h(w, r)
	}
}

// methodNotAllowed answers a write method under the UI's own policy, never
// reading anything.
func (s *server) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	security(w, "text/html; charset=utf-8")
	w.Header().Set("Allow", http.MethodGet)
	w.WriteHeader(http.StatusMethodNotAllowed)
	_ = s.tmpl.ExecuteTemplate(w, "small.html", http.StatusMethodNotAllowed)
}

// security sets the headers every answer of this package carries: the
// policy, no sniffing and no caching, since every byte is a live read.
func security(w http.ResponseWriter, contentType string) {
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", contentType)
}

// asset serves one embedded static file under the UI's policy.
func (s *server) asset(path, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := staticFiles.ReadFile(path)
		security(w, contentType)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}
}

// renderPage writes one full page at 200 with data, through the named
// template.
func (s *server) renderPage(w http.ResponseWriter, _ *http.Request, name string, data any) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = s.tmpl.ExecuteTemplate(w, name, data)
}

// renderFragment writes one live fragment at 200: the named template's
// output alone, byte for byte what the page's live region holds.
func (s *server) renderFragment(w http.ResponseWriter, _ *http.Request, name string, data any) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = s.tmpl.ExecuteTemplate(w, name, data)
}

// smallStatus answers a gating read's own refusal: a small page at that
// same status, with no task data.
func (s *server) smallStatus(w http.ResponseWriter, r *http.Request, status int) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = s.tmpl.ExecuteTemplate(w, "small.html", status)
}

// notFound answers an unknown path, task id or method this package does not
// serve, without reading anything.
func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	security(w, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_ = s.tmpl.ExecuteTemplate(w, "notfound.html", nil)
}
