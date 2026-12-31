package step7_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	leases "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const host = "homeserver"

var instance = id(10)
var old = id(11)
var fresh = id(12)

const secret = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const nextSecret = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const events = "/v1/events"
const submit = "/v1/leases"

func lookup() string         { return "/v1/sessions/" + old + "/lease" }
func leasePath(n int) string { return "/v1/leases/" + id(n) }
func wireFile(t *testing.T, name string) object {
	t.Helper()
	var m object
	must(t, json.Unmarshal(read(t, "testdata/"+name+".json"), &m))
	return m
}

type session struct {
	ID     string `json:"session_id"`
	Secret string `json:"secret"`
}
type sessions struct {
	Current  session   `json:"current"`
	Retiring []session `json:"retiring"`
}

func (f *fixture) sessions(t *testing.T) sessions {
	t.Helper()
	path := string(f.cfg.Hostres.SessionsFile)
	info, err := os.Stat(path)
	must(t, err)
	equal(t, info.Mode().Perm(), os.FileMode(0600))
	var s sessions
	must(t, json.Unmarshal(read(t, path), &s))
	return s
}

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type reply struct {
	code   int
	body   string
	kind   string
	err    error
	stream io.ReadCloser
}
type call struct {
	req    *http.Request
	body   string
	answer chan reply
	taken  bool
}

func (c *call) json(t *testing.T, code int, schema string, payload object) {
	t.Helper()
	raw := encode(t, payload)
	_, err := wire.Decode(schema+".schema.json", []byte(raw))
	must(t, err)
	c.answer <- reply{code: code, body: raw, kind: "application/json"}
}
func (c *call) unknown(t *testing.T) {
	t.Helper()
	c.json(t, 404, "error", object{"code": "unknown_lease", "message": "no lease"})
}
func (c *call) recovering(t *testing.T) {
	t.Helper()
	c.json(t, 503, "error", object{"code": "daemon_recovering", "message": "unavailable", "retry_after_s": 1})
}
func frames(t *testing.T, evs ...object) string {
	t.Helper()
	var b strings.Builder
	for _, ev := range evs {
		raw := encode(t, ev)
		_, err := wire.Decode("event.schema.json", []byte(raw))
		must(t, err)
		fmt.Fprintf(&b, "id: %v\ndata: %s\n\n", ev["seq"], raw)
	}
	return b.String()
}
func (c *call) stream(t *testing.T, evs ...object) {
	t.Helper()
	c.answer <- reply{code: 200, body: frames(t, evs...), kind: "text/event-stream"}
}

type lab struct {
	*fixture
	t              *testing.T
	arrivals       chan *call
	calls          []*call
	service        *leases.Manager
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan error
	lastEventSeq   *int
	opens          int
	ended          bool
	ttl            int
	status, health object
	holdHeartbeat  bool
	// statusErr, when set, is the outage every status read meets.
	statusErr error
}

func scenario(t *testing.T, fn func(*testing.T, *lab)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		b := &lab{fixture: setup(t, time.Now), t: t, arrivals: make(chan *call, 128), ttl: 300, status: wireFile(t, "status"), health: wireFile(t, "health")}
		b.status["instance_id"], b.health["instance_id"] = instance, instance
		defer func() {
			if b.cancel != nil {
				b.cancel()
				synctest.Wait()
			}
		}()
		fn(t, b)
	})
}
func (b *lab) start() {
	b.startWithState(leases.StateFor(b.engine))
}
func (b *lab) startWithState(state leases.State) {
	b.t.Helper()
	b.startWithTransport(state, roundTrip(b.exchange))
}
func (b *lab) startWithTransport(state leases.State, transport http.RoundTripper) {
	b.t.Helper()
	b.ctx, b.cancel = context.WithCancel(b.t.Context())
	b.done = make(chan error, 1)
	b.service = leases.New(state, b.cfg, transport)
	go func() { b.done <- b.service.Run(b.ctx) }()
}
func (b *lab) stop() {
	b.t.Helper()
	b.cancel()
	synctest.Wait()
	select {
	case err := <-b.done:
		if err != nil && !errors.Is(err, context.Canceled) {
			b.t.Logf("Run exited with %v", err)
		}
	default:
		b.t.Fatal("Run did not stop after cancellation")
	}
	b.cancel = nil
}

// Only the test goroutine answers requests or changes broker state. A call can
// stay in flight while the peer connection commits, or while Run is restarted.
func (b *lab) exchange(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
	}
	if r.URL.Path == submit {
		var request struct {
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			return nil, err
		}
		var sid string
		if err := b.peer.QueryRowContext(r.Context(), "SELECT json_extract(broker_ref,'$.session_id') FROM stage_runs WHERE json_extract(broker_ref,'$.request_id')=?", request.RequestID).Scan(&sid); err != nil {
			b.t.Errorf("submit without committed intent: %v", err)
			return nil, err
		}
		raw, err := os.ReadFile(string(b.cfg.Hostres.SessionsFile))
		if err != nil {
			b.t.Errorf("sessions file at submit: %v", err)
			return nil, err
		}
		var saved sessions
		if err := json.Unmarshal(raw, &saved); err != nil {
			b.t.Errorf("sessions file at submit: %v", err)
			return nil, err
		}
		persisted := false
		for _, s := range append(saved.Retiring, saved.Current) {
			if s.ID == sid && r.Header.Get("Authorization") == "Bearer "+s.Secret {
				persisted = true
			}
		}
		if !persisted {
			b.t.Errorf("submit credential missing for persisted session %s", sid)
		}
	}
	if r.URL.Path == "/v1/status" {
		// Every capacity pass and scheduling round reads it, so it is answered here, off the test's turn.
		return b.answerStatus(r)
	}
	c := &call{req: r, body: string(body), answer: make(chan reply, 1)}
	select {
	case b.arrivals <- c:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	select {
	case a := <-c.answer:
		if a.err != nil {
			return nil, a.err
		}
		h := make(http.Header)
		h.Set("Content-Type", a.kind)
		h.Set(wire.VersionHeader, wire.WireVersion)
		body := a.stream
		if body == nil {
			body = io.NopCloser(strings.NewReader(a.body))
		}
		return &http.Response{StatusCode: a.code, Header: h, Request: r, Body: body}, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func (b *lab) answerStatus(r *http.Request) (*http.Response, error) {
	if b.statusErr != nil {
		return nil, b.statusErr
	}
	equal(b.t, r.Method, http.MethodGet)
	equal(b.t, r.Header.Get("Authorization"), "")
	raw := encode(b.t, b.status)
	if _, err := wire.Decode("status.schema.json", []byte(raw)); err != nil {
		b.t.Errorf("fixture status: %v", err)
		return nil, err
	}
	h := http.Header{"Content-Type": {"application/json"}}
	h.Set(wire.VersionHeader, wire.WireVersion)
	return &http.Response{StatusCode: http.StatusOK, Header: h, Request: r, Body: io.NopCloser(strings.NewReader(raw))}, nil
}

// advance moves the synctest bubble's virtual clock.
func advance(d time.Duration) {
	time.Sleep(d) //nolint:forbidigo // the bubble's clock: no real time passes
}

func (b *lab) pump() {
	b.t.Helper()
	for {
		synctest.Wait()
		select {
		case c := <-b.arrivals:
			b.calls = append(b.calls, c)
			b.housekeeping(c)
		default:
			return
		}
	}
}
func (b *lab) housekeeping(c *call) {
	t := b.t
	t.Helper()
	p := c.req.URL.Path
	var schema string
	switch {
	case p == "/v1/sessions":
		schema = "session-open"
	case strings.HasSuffix(p, "/heartbeat"):
		schema = "heartbeat-request"
	case p == submit:
		schema = "lease-request"
	case strings.HasSuffix(p, "/release"):
		schema = "release-request"
	}
	if schema != "" {
		equal(t, c.req.Method, "POST")
		_, err := wire.Decode(schema+".schema.json", []byte(c.body))
		must(t, err)
	} else {
		equal(t, c.req.Method, "GET")
	}
	switch {
	case p == "/v1/sessions":
		var request object
		must(t, json.Unmarshal([]byte(c.body), &request))
		equal(t, request["tenant"], any("faro"))
		equal(t, request["tenant_token"], any(tenantToken))
		equal(t, request["ttl_s"], any(float64(300)))
		if v, ok := request["bind_peer"]; ok {
			equal(t, v, any(false))
		}
		b.opens++
		sid, key := old, secret
		if b.opens == 2 {
			sid, key = fresh, nextSecret
		}
		if b.opens > 2 {
			t.Fatal("opened a third session")
		}
		c.json(t, 201, "session", object{"session_id": sid, "secret": key, "host_id": host, "tenant": "faro", "holder": request["holder"], "ttl_s": b.ttl, "bind_peer": false, "state": "active", "opened_at": time.Now().UTC().Format(time.RFC3339Nano), "expires_at": time.Now().Add(time.Duration(b.ttl) * time.Second).UTC().Format(time.RFC3339Nano)})
	case strings.HasSuffix(p, "/heartbeat"):
		sid, key := old, secret
		if p == "/v1/sessions/"+fresh+"/heartbeat" {
			sid, key = fresh, nextSecret
		}
		equal(t, p, "/v1/sessions/"+sid+"/heartbeat")
		equal(t, c.req.Header.Get("Authorization"), "Bearer "+key)
		if b.holdHeartbeat {
			return
		}
		if b.ended && sid == old {
			c.json(t, 410, "error", object{"code": "session_ended", "message": "expired", "session_end_reason": "ttl_elapsed"})
		} else {
			c.json(t, 200, "heartbeat-response", object{"session_id": sid, "ttl_s": b.ttl, "state": "active", "leases": []any{}, "expires_at": time.Now().Add(time.Duration(b.ttl) * time.Second).UTC().Format(time.RFC3339Nano)})
		}
	case p == submit && b.ended && c.req.Header.Get("Authorization") == "Bearer "+secret:
		// A sender may replay in S until it learns about rotation.
		c.json(t, 410, "error", object{"code": "session_ended", "message": "expired", "session_end_reason": "ttl_elapsed"})
	case p == "/v1/health":
		c.json(t, 200, "health", b.health)
	case p == "/v1/metrics":
		m := brokertest.EmptyMetrics(b.health)
		if b.lastEventSeq != nil {
			m["last_event_seq"] = *b.lastEventSeq
		}
		c.json(t, 200, "metrics", m)
	default:
		return
	}
	c.taken = true
}
func (b *lab) nextWhere(desc string, match func(*call) bool) *call {
	b.t.Helper()
	for range 601 {
		b.pump()
		for _, c := range b.calls {
			if !c.taken && c.req.Context().Err() == nil && match(c) {
				c.taken = true
				return c
			}
		}
		select {
		case err := <-b.done:
			b.t.Fatalf("Run returned %v while waiting for %s", err, desc)
		default:
		}
		advance(time.Second)
	}
	b.t.Fatalf("missing broker call %s", desc)
	return nil
}
func (b *lab) next(path string) *call {
	b.t.Helper()
	return b.nextWhere(path, func(c *call) bool { return c.req.URL.Path == path })
}
func (b *lab) count(path string) int {
	n := 0
	for _, c := range b.calls {
		if c.req.URL.Path == path {
			n++
		}
	}
	return n
}

type handled struct {
	outcome leases.Outcome
	err     error
}

func (b *lab) handle(c contract.CommandRecord) <-chan handled {
	return b.handleWithSlice(c, "")
}

func (b *lab) handleWithSlice(c contract.CommandRecord, slice string) <-chan handled {
	b.t.Helper()
	done := make(chan handled, 1)
	ctx, svc := b.ctx, b.service
	attempt := value[int64](b.t, b.peer, "SELECT attempts FROM outbox WHERE id=?", c.ID)
	go func() {
		outcome, err := svc.Handle(ctx, c, attempt)
		if err == nil && c.Kind == contract.CommandKindStartJob && (outcome == "granted" || outcome == "terminal") {
			err = b.manifestAtHandoff(ctx, c, outcome, slice)
		}
		done <- handled{outcome, err}
	}()
	return done
}
func (b *lab) manifestAtHandoff(ctx context.Context, c contract.CommandRecord, outcome leases.Outcome, slice string) error {
	raw, err := os.ReadFile(runDir(c) + "/lease.json")
	if err != nil {
		return err
	}
	var ref leases.LeaseRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return err
	}
	var sid contract.UUID
	if err := b.peer.QueryRowContext(ctx, "SELECT json_extract(broker_ref,'$.session_id') FROM stage_runs WHERE id=?", *c.StageRunID).Scan(&sid); err != nil {
		return err
	}
	if ref.SessionID != sid || ref.RequestID != string(c.ID) || ref.LeaseID != contract.UUID(id(50)) || ref.Seq != 47 {
		return fmt.Errorf("incorrect lease.json at handoff: %s", raw)
	}
	if outcome == "granted" && slice != "" && (ref.Slice == nil || string(*ref.Slice) != slice) {
		return fmt.Errorf("lease.json at handoff has %s, want cgroup slice %q", raw, slice)
	}
	return nil
}
func (b *lab) redispatch(c contract.CommandRecord) <-chan handled {
	b.t.Helper()
	must(b.t, b.engine.Startup(b.t.Context()))
	// A normal restart requeues outbox work. Only its newly claimed handler may send it.
	submits, lookups := b.count(submit), b.count(lookup())
	b.start()
	b.next(events)
	equal(b.t, b.count(submit), submits)
	equal(b.t, b.count(lookup()), lookups)
	claimed := b.claim(b.t, c.Kind)
	equal(b.t, claimed.ID, c.ID)
	return b.handle(claimed)
}
func (b *lab) waitFor(desc string, ok func() bool) {
	b.t.Helper()
	for range 601 {
		b.pump()
		if ok() {
			return
		}
		advance(time.Second)
	}
	b.t.Fatal("timed out waiting for " + desc)
}
func (b *lab) finished(done <-chan handled, want leases.Outcome) {
	b.t.Helper()
	b.waitFor("command", func() bool {
		select {
		case result := <-done:
			must(b.t, result.err)
			equal(b.t, result.outcome, want)
			return true
		default:
			return false
		}
	})
}
func (b *lab) cursor() string {
	return value[string](b.t, b.peer, "SELECT CAST(seq AS TEXT) FROM broker_cursor WHERE host_id=?", host)
}
func (b *lab) seedCursor(seq int) {
	exec(b.t, b.peer, "INSERT INTO broker_cursor (host_id,instance_id,seq,updated_at) VALUES(?,?,?,?)", host, instance, seq, stamp)
}
func (b *lab) prepare(key string) contract.CommandRecord {
	b.t.Helper()
	return b.fixture.prepare(b.t, key)
}

func (f *fixture) prepare(t *testing.T, key string) contract.CommandRecord {
	t.Helper()
	c := f.admit(t, key)
	must(t, os.MkdirAll(runDir(c), 0700))
	must(t, os.WriteFile(runDir(c)+"/job.json", []byte(encode(t, c.Payload["job"])), 0600))
	return c
}
func (b *lab) intent(c contract.CommandRecord, sid string) {
	ref := object{"session_id": sid, "request_id": c.ID}
	exec(b.t, b.peer, "UPDATE stage_runs SET broker_ref=? WHERE id=?", encode(b.t, ref), *c.StageRunID)
}
func (b *lab) checkSubmit(c *call, cmd contract.CommandRecord, sid, key string) {
	t := b.t
	t.Helper()
	equal(t, c.req.Header.Get("Authorization"), "Bearer "+key)
	equal(t, value[string](t, b.peer, "SELECT json_extract(broker_ref,'$.session_id')||'/'||json_extract(broker_ref,'$.request_id') FROM stage_runs WHERE id=?", *cmd.StageRunID), sid+"/"+string(cmd.ID))
	var actual object
	must(t, json.Unmarshal([]byte(c.body), &actual))
	equal(t, encode(t, actual), encode(t, b.expectedSubmit(cmd)))
	timeout, present := actual["wait_timeout_s"]
	equal(t, present, true)
	equal(t, timeout, nil)
	equal(t, actual["class"], any("work"))
	equal(t, actual["request_id"], any(string(cmd.ID)))
}
func (b *lab) expectedSubmit(cmd contract.CommandRecord) object {
	t := b.t
	t.Helper()
	job := cmd.Payload["job"].(object)
	// The request takes the job's capacity row as it is, whatever the stage's kind.
	capacity := job["capacity"].(object)
	seq := value[int64](t, b.peer, "SELECT seq FROM tasks WHERE id=?", *cmd.TaskID)
	return object{"request_id": string(cmd.ID), "class": "work", "cpu_tokens": capacity["cpu_tokens"], "mem_mib": capacity["mem_mib"],
		"gpu": "none", "wait_timeout_s": nil, "max_hold_s": job["timeouts"].(object)["wall_s"],
		"holder_label": fmt.Sprintf("faro task %d %s", seq, job["stage"])}
}

func (b *lab) view(cmd contract.CommandRecord, n int, sid, state string, rev int) object {
	t := b.t
	tmpl := "granted"
	if state == "queued" {
		tmpl = "queued"
	}
	v := wireFile(t, tmpl)
	v["host_id"], v["session_id"], v["lease_id"], v["seq"], v["rev"] = host, sid, id(n), 47, rev
	v["enqueued_at"] = stamp
	req := b.expectedSubmit(cmd)
	v["request"], v["tenant"], v["class"], v["session_holder"] = req, "faro", "work", "faro"
	if g, ok := v["grant"].(object); ok {
		v["granted_at"] = stamp
		env := g["env"].(object)
		env["HOSTRES_LEASE"], env["HOSTRES_MEM_MIB"] = id(n), fmt.Sprint(req["mem_mib"])
		for _, key := range []string{"HOSTRES_CPU", "OMP_NUM_THREADS", "MKL_NUM_THREADS", "NUMEXPR_MAX_THREADS", "OPENBLAS_NUM_THREADS"} {
			env[key] = fmt.Sprint(req["cpu_tokens"])
		}
		env["HOSTRES_ENDPOINT"] = string(b.cfg.Hostres.Endpoint)
		g["threads"] = req["cpu_tokens"]
	}
	v["state"] = state
	switch state {
	case "draining":
		v["end_reason"] = "session_expired"
	case "expired", "released":
		delete(v, "grant")
		v["ended_at"] = stamp
		v["end_reason"] = "session_expired"
		if state == "released" {
			v["end_reason"] = "client_release"
		}
		v["usage"] = wireFile(t, "receipt")["usage"]
	}
	return v
}

// The transport suite knows the adapter's private blob and can seed a
// recorded snapshot before a rollback. The public projection is asserted
// separately through broker_status and broker_version.
func (b *lab) seedView(cmd contract.CommandRecord, n int, state string, rev int) {
	view := object{"lease_id": id(n), "session_id": old, "state": state, "rev": rev,
		"confirmed": false, "end_reason": nil, "waited_ms": nil, "wait_ms_by_reason": object{}, "usage": nil,
		"instance_id": b.health["instance_id"]}
	status := "lost"
	settled := false
	var reason any
	switch state {
	case "queued":
		status = "waiting"
	case "granted":
		status = "held"
	case "expired", "draining":
		settled = state == "expired"
		view["end_reason"] = "session_expired"
		reason = "expired"
	case "released":
		settled = true
		status, reason = "ended", "released"
		view["end_reason"] = "client_release"
	}
	ref := object{"request_id": cmd.ID, "session_id": old, "lease_id": id(n), "view": view}
	exec(b.t, b.peer, `UPDATE stage_runs SET broker_ref=?,broker_status=?,broker_reason=?,broker_version=?,broker_settled=? WHERE id=?`,
		encode(b.t, ref), status, reason, rev, settled, *cmd.StageRunID)
}

func (b *lab) confirmRelease(c *call, n int, key string) {
	t := b.t
	t.Helper()
	equal(t, c.req.Header.Get("Authorization"), "Bearer "+key)
	var request object
	must(t, json.Unmarshal([]byte(c.body), &request))
	equal(t, request["outcome"], any("abandoned"))
	receipt := wireFile(t, "receipt")
	receipt["lease_id"], receipt["outcome"], receipt["seq"] = id(n), "abandoned", 47
	c.json(t, http.StatusOK, "release-receipt", receipt)
}

func (b *lab) activeAlert(kind contract.AlertKind, cmd contract.CommandRecord) int {
	b.t.Helper()
	return value[int](b.t, b.peer, "SELECT count(*) FROM alerts WHERE kind=? AND subject=? AND cleared_event_id IS NULL", kind, *cmd.StageRunID)
}
