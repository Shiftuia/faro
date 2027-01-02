package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/engine"
)

// readTimeLayout is the wire form of the time a read is evaluated at.
const readTimeLayout = "2006-01-02T15:04:05.000000000Z"

const (
	defaultPageLimit = 100
	maxPageLimit     = 500
)

// BrokerSample is the adapter's live wait of one run's reservation. It is
// opaque: it is passed through unchanged.
type BrokerSample struct {
	Run  contract.UUID
	Ref  contract.BrokerRef
	Wait map[string]any
}

// HostFacts are the health facts only the daemon knows.
type HostFacts struct {
	Revision    contract.GitSHA
	Broker      contract.HealthBroker
	Runners     []contract.HealthRunnersElem
	Disk        contract.HealthDisk
	Config      contract.HealthConfig
	EngineLagMs int
}

// ReadDeps are what the daemon supplies to the read handlers.
type ReadDeps struct {
	// Now is the read clock; nil means time.Now.
	Now func() time.Time
	// Host answers the facts of /v1/health that only the daemon knows. Without it
	// the report cannot be served.
	Host func(context.Context) (HostFacts, error)
	// BrokerSample answers a run's live adapter wait; nil means there is none.
	BrokerSample func(context.Context, contract.UUID) (BrokerSample, bool)
	// Nodes answers the one current health of the configured nodes. Without Nodes every configured node is not probed.
	Nodes func() node.Book
	// Config answers the configuration in force at each request, so a reload reaches the
	// handlers; nil means the fixed configuration the handler was built with.
	Config func() contract.Config
	// Catalog answers the model catalog in force at each request, like Config; nil is the empty catalog, which
	// prices nothing.
	Catalog func() pricing.Catalog
	// MCP answers the MCP registry in force at each request, like Config; nil is the empty registry.
	MCP func() mcp.Registry
	// Roles is the agent-skills port the waits and the work types' routed models read the roles from; nil
	// means no role is known to a read.
	Roles engine.Roles
}

// NewReadHandler serves the fifteen read routes with default dependencies: the wall
// clock, no live broker samples and no host facts, so /v1/health is refused.
func NewReadHandler(db *sql.DB, cfg contract.Config) http.Handler {
	return NewReadHandlerWith(db, cfg, ReadDeps{})
}

// NewReadHandlerWith serves the read routes. A caller is the configured client
// whose token digest matches its bearer token, with the read permission, except
// on /v1/health, which probes use without a credential. Waits and aging are
// evaluated at the time of the request.
func NewReadHandlerWith(db *sql.DB, cfg contract.Config, deps ReadDeps) http.Handler {
	current := deps.Config
	if current == nil {
		current = func() contract.Config { return cfg }
	}
	r := reader{db: db, cfg: current, deps: deps}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/tasks", r.authorized(r.listTasks))
	mux.HandleFunc("GET /v1/tasks/{id}", r.authorized(r.taskDetail))
	mux.HandleFunc("GET /v1/tasks/{id}/result", r.authorized(r.taskResult))
	mux.HandleFunc("GET /v1/stage-runs/{id}", r.authorized(r.stageRun))
	mux.HandleFunc("GET /v1/maintenance/{id}", r.authorized(r.maintenanceCommand))
	mux.HandleFunc("GET /v1/queue", r.authorized(r.queue))
	mux.HandleFunc("GET /v1/switches", r.authorized(r.switches))
	mux.HandleFunc("GET /v1/nodes", r.authorized(r.nodes))
	mux.HandleFunc("GET /v1/quota", r.authorized(r.quota))
	mux.HandleFunc("GET /v1/events", r.authorized(r.events))
	mux.HandleFunc("GET /v1/insights/{name}", r.authorized(r.insight))
	mux.HandleFunc("GET /v1/work-types", r.authorized(r.workTypes))
	mux.HandleFunc("GET /v1/models", r.authorized(r.models))
	mux.HandleFunc("GET /v1/mcp", r.authorized(r.mcpList))
	mux.HandleFunc("GET /v1/health", r.health)
	return mux
}

type reader struct {
	db   *sql.DB
	cfg  func() contract.Config
	deps ReadDeps
}

func (r reader) catalog() pricing.Catalog {
	if r.deps.Catalog == nil {
		return pricing.Catalog{}
	}
	return r.deps.Catalog()
}

func (r reader) now() time.Time {
	if r.deps.Now != nil {
		return r.deps.Now().UTC()
	}
	return time.Now().UTC()
}

func (r reader) timestamp() contract.Timestamp {
	return contract.Timestamp(r.now().Format(readTimeLayout))
}

func (r reader) live() engine.Live {
	live := engine.Live{Nodes: r.deps.Nodes, Roles: r.deps.Roles, Catalog: r.catalog()}
	if r.deps.BrokerSample != nil {
		live.Sample = func(ctx context.Context, run contract.UUID) (engine.BrokerSample, bool) {
			sample, ok := r.deps.BrokerSample(ctx, run)
			return engine.BrokerSample(sample), ok
		}
	}
	return live
}

// authorized wraps a read in the bearer check and the read permission.
func (r reader) authorized(handle http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		client, ok := caller(req, r.cfg().Clients)
		if !ok {
			fail(w, req, &engine.Refusal{Code: contract.ErrorCodeUnauthenticated, Detail: "a known bearer token is required"})
			return
		}
		if !slices.Contains(client.May, contract.ConfigClientsElemMayElemRead) {
			fail(w, req, &engine.Refusal{Code: contract.ErrorCodeForbidden, Detail: "the client lacks read"})
			return
		}
		handle(w, req)
	}
}

func (r reader) taskDetail(w http.ResponseWriter, req *http.Request) {
	// An id of no task, well formed or not, is simply unknown; so is a seq of none.
	id, found, err := engine.ResolveTask(req.Context(), r.db, req.PathValue("id"))
	if err != nil {
		fail(w, req, err)
		return
	}
	var detail contract.TaskDetail
	if found {
		detail, found, err = engine.TaskDetailWith(req.Context(), r.db, r.cfg(), r.timestamp(), id, r.live())
	}
	if err != nil {
		fail(w, req, err)
		return
	}
	if !found {
		fail(w, req, &engine.Refusal{Code: contract.ErrorCodeUnknownTask, Detail: "unknown task"})
		return
	}
	answer(w, req, detail)
}

func (r reader) taskResult(w http.ResponseWriter, req *http.Request) {
	id, found, err := engine.ResolveTask(req.Context(), r.db, req.PathValue("id"))
	if err != nil {
		fail(w, req, err)
		return
	}
	var result contract.TaskResult
	if found {
		result, found, err = engine.TaskResultWith(req.Context(), r.db, r.cfg(), r.timestamp(), id, r.live())
	}
	if err != nil {
		fail(w, req, err)
		return
	}
	if !found {
		fail(w, req, &engine.Refusal{Code: contract.ErrorCodeUnknownTask, Detail: "unknown task"})
		return
	}
	answer(w, req, result)
}

func (r reader) stageRun(w http.ResponseWriter, req *http.Request) {
	run, found, err := engine.StageRunRead(req.Context(), r.db, r.cfg(), r.catalog(), contract.UUID(req.PathValue("id")))
	if err != nil {
		fail(w, req, err)
		return
	}
	if !found {
		fail(w, req, &engine.Refusal{Code: contract.ErrorCodeNotFound, Detail: "unknown stage run"})
		return
	}
	answer(w, req, run)
}

func (r reader) maintenanceCommand(w http.ResponseWriter, req *http.Request) {
	// An id of no run_maintenance command, well formed or not, is simply unknown.
	id := contract.UUID(req.PathValue("id"))
	doc, found, err := engine.MaintenanceCommandRead(req.Context(), r.db, id)
	if err != nil {
		fail(w, req, err)
		return
	}
	if !found {
		fail(w, req, &engine.Refusal{Code: contract.ErrorCodeNotFound, Detail: "unknown maintenance command"})
		return
	}
	answer(w, req, doc)
}

func (r reader) queue(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	doc, err := engine.Queue(req.Context(), r.db, r.cfg(), r.timestamp(), r.live())
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) switches(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	doc, err := engine.Switches(req.Context(), r.db, r.cfg(), r.timestamp())
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) nodes(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	book := node.NewBook(r.cfg(), r.now())
	if r.deps.Nodes != nil {
		book = r.deps.Nodes()
	}
	doc, err := engine.Nodes(req.Context(), r.db, r.cfg(), book, r.now())
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) quota(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	doc, err := engine.Quota(req.Context(), r.db, r.cfg(), r.timestamp())
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) workTypes(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	doc, err := engine.WorkTypes(req.Context(), r.db, r.cfg(), r.deps.Roles, r.catalog())
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) models(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	answer(w, req, engine.ChoosableModels(r.cfg(), r.catalog()))
}

func (r reader) listTasks(w http.ResponseWriter, req *http.Request) {
	q, err := newQuery(req, "state", "repo", "label", "any_label", "work_type", "text", "archived", "before_seq", "limit")
	if err != nil {
		fail(w, req, invalid(err))
		return
	}
	query := engine.TaskListQuery{Now: r.timestamp()}
	if query.Limit, err = q.limit(); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if err := q.taskFilters(&query); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if text, ok := q.get("before_seq"); ok {
		n, err := positive(text)
		if err != nil {
			fail(w, req, invalid(errors.New("before_seq must be a positive integer")))
			return
		}
		seq := contract.Seq(n)
		query.BeforeSeq = &seq
	}
	doc, err := engine.TaskList(req.Context(), r.db, query)
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

// maxTextChars is the longest text filter a list takes, in characters (code points), as the schema's maxLength counts.
const maxTextChars = 200

// taskFilters reads the list's filters: each one present is a value of its type, never empty.
func (q query) taskFilters(out *engine.TaskListQuery) error {
	if text, ok := q.get("state"); ok {
		state := contract.TaskState(text)
		if !slices.Contains(engine.TaskStates, state) {
			return errors.New("state is not a task state")
		}
		out.State = &state
	}
	if text, ok := q.get("repo"); ok {
		if !validKeyText(text) {
			return errors.New("repo is not a repo id")
		}
		repo := contract.Key(text)
		out.Repo = &repo
	}
	if text, ok := q.get("work_type"); ok {
		if !validKeyText(text) {
			return errors.New("work_type is not a work type name")
		}
		name := contract.Key(text)
		out.WorkType = &name
	}
	var err error
	if out.Labels, err = q.labels("label"); err != nil {
		return err
	}
	if out.AnyLabels, err = q.labels("any_label"); err != nil {
		return err
	}
	if text, ok := q.get("text"); ok {
		out.Words = engine.TextWords(text)
		if !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxTextChars || len(out.Words) == 0 {
			return errors.New("text must be UTF-8 holding a word and at most 200 characters")
		}
	}
	if text, ok := q.get("archived"); ok {
		if text != "true" && text != "false" {
			return errors.New("archived must be true or false")
		}
		out.IncludeArchived = text == "true"
	}
	return nil
}

// maxLabelValues is how many values one label filter takes: as many as a task holds labels, the maxItems of the
// parameter in contracts/api.v1.yaml.
const maxLabelValues = 32

// labels reads a repeatable label filter: nil when absent, else at most maxLabelValues values, each a task label.
func (q query) labels(name string) ([]contract.TaskLabel, error) {
	values := q.values[name]
	if len(values) > maxLabelValues {
		return nil, fmt.Errorf("%s takes at most %d values", name, maxLabelValues)
	}
	var labels []contract.TaskLabel
	for _, value := range values {
		if !validKeyText(value) {
			return nil, errors.New(name + " is not a task label")
		}
		labels = append(labels, contract.TaskLabel(value))
	}
	return labels, nil
}

// validKeyText is the key rule: 1 to 64 characters, no ASCII whitespace or control character.
func validKeyText(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) < 1 || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for i := range len(s) {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func (r reader) events(w http.ResponseWriter, req *http.Request) {
	q, err := newQuery(req, "since", "task", "notify_ref", "limit")
	if err != nil {
		fail(w, req, invalid(err))
		return
	}
	query := engine.EventsQuery{}
	if query.Limit, err = q.limit(); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if text, ok := q.get("since"); ok {
		n, err := nonNegative(text)
		if err != nil {
			fail(w, req, invalid(errors.New("since must be a non-negative integer")))
			return
		}
		query.Since = n
	}
	if text, ok := q.get("task"); ok {
		if !isUUIDv7(text) {
			fail(w, req, invalid(errors.New("task must be a task id")))
			return
		}
		id := contract.UUID(text)
		query.Task = &id
	}
	if text, ok := q.get("notify_ref"); ok {
		ref := contract.NotifyRef(text)
		query.NotifyRef = &ref
	}
	doc, err := engine.Events(req.Context(), r.db, query)
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

func (r reader) insight(w http.ResponseWriter, req *http.Request) {
	name := contract.InsightName(req.PathValue("name"))
	if !slices.Contains(insightNames, name) {
		fail(w, req, &engine.Refusal{Code: contract.ErrorCodeNotFound, Detail: "unknown insight"})
		return
	}
	// group_by belongs to the usage insight alone; any other refuses it as an unknown parameter.
	allowed := []string{"from", "to"}
	if name == contract.InsightNameUsage {
		allowed = append(allowed, "group_by")
	}
	q, err := newQuery(req, allowed...)
	if err != nil {
		fail(w, req, invalid(err))
		return
	}
	query := engine.InsightQuery{Name: name, Config: r.cfg(), Catalog: r.catalog()}
	if text, ok := q.get("group_by"); ok {
		if query.GroupBy, err = usageDimensions(text); err != nil {
			fail(w, req, invalid(err))
			return
		}
	}
	if query.From, err = q.instant("from"); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if query.To, err = q.instant("to"); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if query.From.After(query.To) {
		fail(w, req, invalid(errors.New("from is after to")))
		return
	}
	doc, err := engine.Insight(req.Context(), r.db, query)
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

// usageDimensions reads group_by: a comma list of dimensions, each known and given once, in request order.
func usageDimensions(text string) ([]contract.UsageDimension, error) {
	var out []contract.UsageDimension
	for _, part := range strings.Split(text, ",") {
		d := contract.UsageDimension(part)
		if !slices.Contains(engine.UsageDimensions, d) {
			return nil, errors.New("group_by names no usage dimension: " + strconv.Quote(part))
		}
		if slices.Contains(out, d) {
			return nil, errors.New("group_by repeats " + part)
		}
		out = append(out, d)
	}
	return out, nil
}

// health is open to probes: it checks no credential and serves nothing that is
// not already derived from the database and the daemon.
func (r reader) health(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	if r.deps.Host == nil {
		slog.ErrorContext(req.Context(), "health refused", "error", "no host facts are wired")
		fail(w, req, errors.New("api: no host facts"))
		return
	}
	facts, err := r.deps.Host(req.Context())
	if err != nil {
		fail(w, req, err)
		return
	}
	doc, err := engine.Health(req.Context(), r.db, r.cfg(), r.timestamp(), engine.HostFacts(facts))
	if err != nil {
		fail(w, req, err)
		return
	}
	answer(w, req, doc)
}

// answer sends a read's document, or refuses one the read client could not take:
// a typed error says more than a cut or rejected body.
func answer(w http.ResponseWriter, req *http.Request, doc any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(doc); err != nil {
		fail(w, req, fmt.Errorf("api: encode answer: %w", err))
		return
	}
	if body.Len() > decode.MaxReadAnswerBytes {
		fail(w, req, fmt.Errorf("api: the answer has %d bytes, over the read budget", body.Len()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body.Bytes()); err != nil {
		slog.WarnContext(req.Context(), "reply not written", "path", req.URL.Path, "error", err)
	}
}

var insightNames = []contract.InsightName{
	contract.InsightNameUsage, contract.InsightNameTime, contract.InsightNameFailureRate, contract.InsightNameModels,
}

// query is a request's parameters, each allowed only by name and, repeatedParameters excepted, once.
type query struct{ values url.Values }

// repeatedParameters may be given more than once; every other parameter of every read is given once.
var repeatedParameters = []string{"label", "any_label"}

func newQuery(req *http.Request, allowed ...string) (query, error) {
	// URL.Query drops a pair it cannot read, which would answer another question
	// than the one asked (INV-3).
	values, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return query{}, errors.New("malformed query")
	}
	for name, all := range values {
		if !slices.Contains(allowed, name) {
			return query{}, errors.New("unknown parameter " + strconv.Quote(name))
		}
		if len(all) != 1 && !slices.Contains(repeatedParameters, name) {
			return query{}, errors.New("parameter " + name + " is repeated")
		}
	}
	return query{values: values}, nil
}

// noParameters refuses any query, a bare "?" included: the route answers one question, and a query part names
// another.
func noParameters(req *http.Request) error {
	if req.URL.ForceQuery {
		return errors.New("malformed query")
	}
	_, err := newQuery(req)
	return err
}

func (q query) get(name string) (string, bool) {
	if !q.values.Has(name) {
		return "", false
	}
	return q.values.Get(name), true
}

// limit is the page size: 1 to 500, 100 when absent.
func (q query) limit() (int, error) {
	text, ok := q.get("limit")
	if !ok {
		return defaultPageLimit, nil
	}
	n, err := positive(text)
	if err != nil || n > maxPageLimit {
		return 0, errors.New("limit must be an integer from 1 to 500")
	}
	return int(n), nil
}

func (q query) instant(name string) (time.Time, error) {
	text, ok := q.get(name)
	if !ok || !isTimestamp(text) {
		return time.Time{}, errors.New(name + " must be an RFC 3339 UTC timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, errors.New(name + " must be an RFC 3339 UTC timestamp")
	}
	return t.UTC(), nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func nonNegative(text string) (int64, error) {
	if !isDigits(text) {
		return 0, errors.New("not a non-negative integer")
	}
	return strconv.ParseInt(text, 10, 64)
}

func positive(text string) (int64, error) {
	n, err := nonNegative(text)
	if err == nil && n < 1 {
		err = errors.New("not positive")
	}
	return n, err
}

// isUUIDv7 is the canonical lowercase 8-4-4-4-12 form of a version 7 UUID of the
// RFC 9562 variant, the form of every faro task id.
func isUUIDv7(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
				return false
			}
		}
	}
	return s[14] == '7' && (s[19] == '8' || s[19] == '9' || s[19] == 'a' || s[19] == 'b')
}

// isTimestamp is RFC 3339 in UTC: uppercase T and Z, up to nine fraction digits.
func isTimestamp(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	if len(s) > 20 && (s[19] != '.' || len(s) == 21 || len(s) > 30 || !isDigits(s[20:len(s)-1])) {
		return false
	}
	if len(s) == 20 && s[19] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
