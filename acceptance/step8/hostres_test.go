package step8_test

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const fixtureSecret = "aaaabbbbccccddddaaaabbbbccccdddd"
const leaseEndpoint = "/v1/leases"

type reservation struct {
	request   object
	lease     string
	session   string
	state     string
	reason    string
	confirmed string
	granted   bool
	version   int
	enqueued  time.Time
}

type submitRecord struct {
	session string
	request string
	body    string
}

type wireServer struct {
	b             *lab
	mu            sync.Mutex
	byRequest     map[string]*reservation
	byLease       map[string]*reservation
	sessions      map[string]time.Time
	health        object
	granted       object
	queued        object
	receipt       object
	initial       string
	outage        bool
	refuseEntry   int
	loseReplies   bool
	neverReceive  bool
	holdLookup    string
	submits       []submitRecord
	lookups       []submitRecord
	releases      int
	subscriptions int
	beforeRelease func()
}

func newWireServer(b *lab) *wireServer {
	fixture := func(name string) object {
		return parse[object](b.t, read(b.t, "../step7/testdata/"+name+".json"))
	}
	return &wireServer{
		b: b, byRequest: make(map[string]*reservation), byLease: make(map[string]*reservation),
		sessions: make(map[string]time.Time), initial: "granted",
		health: fixture("health"), granted: fixture("granted"), queued: fixture("queued"), receipt: fixture("receipt"),
	}
}

func (s *wireServer) submissions() []submitRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.submits)
}

func (s *wireServer) requestHistory() (submits, lookups []submitRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.submits), slices.Clone(s.lookups)
}

func (s *wireServer) leaseCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byLease)
}

func (s *wireServer) releaseCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releases
}

func (s *wireServer) subscriptionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subscriptions
}

func (s *wireServer) setBeforeRelease(check func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeRelease = check
}

func (s *wireServer) setHoldLookup(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdLookup = key
}

func sessionSecret(sid string) string {
	return strings.ReplaceAll(sid, "-", "")
}

func (s *wireServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endOverdueWaits()
	path := r.URL.Path
	switch path {
	case "/v1/health":
		return s.reply(r, http.StatusOK, "health", s.health)
	case "/v1/metrics":
		return s.reply(r, http.StatusOK, "metrics", brokertest.EmptyMetrics(s.health))
	case "/v1/status":
		return s.reply(r, http.StatusOK, "status", brokertest.IdleStatus(s.health))
	case "/v1/events":
		s.subscriptions++
		header := make(http.Header)
		header.Set(wire.VersionHeader, wire.WireVersion)
		header.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: &eventStream{done: r.Context().Done()}}, nil
	case "/v1/sessions":
		_, req := s.body(r, "session-open")
		if req["tenant_token"] != fixtureSecret {
			s.b.t.Error("manager did not use the fixture tenant credential")
		}
		sid := string(id(100 + len(s.sessions)))
		s.sessions[sid] = time.Now().Add(15 * time.Second)
		return s.reply(r, http.StatusCreated, "session", object{
			"session_id": sid, "secret": sessionSecret(sid), "host_id": s.health["host_id"],
			"tenant": "faro", "holder": req["holder"], "ttl_s": 15, "bind_peer": false,
			"state": "active", "opened_at": stamp(), "expires_at": s.sessions[sid].UTC().Format(time.RFC3339Nano),
		})
	case leaseEndpoint:
		return s.submit(r)
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) == 4 && parts[1] == "sessions" {
		sid := parts[2]
		s.auth(r, sid)
		switch parts[3] {
		case "heartbeat":
			s.body(r, "heartbeat-request")
			if s.expired(sid) {
				return s.endedSession(r)
			}
			s.sessions[sid] = time.Now().Add(15 * time.Second)
			return s.reply(r, http.StatusOK, "heartbeat-response", object{
				"session_id": sid, "ttl_s": 15, "state": "active", "leases": s.sessionLeases(sid),
				"expires_at": s.sessions[sid].UTC().Format(time.RFC3339Nano),
			})
		case "lease":
			key := r.URL.Query().Get("request_id")
			s.lookups = append(s.lookups, submitRecord{session: sid, request: key})
			if s.outage || key == s.holdLookup {
				return nil, io.ErrUnexpectedEOF
			}
			return s.leaseReply(r, http.StatusOK, s.byRequest[sid+"/"+key])
		}
	}
	if len(parts) >= 3 && parts[1] == "leases" {
		l := s.byLease[parts[2]]
		if l == nil {
			return s.leaseReply(r, http.StatusOK, nil)
		}
		s.auth(r, l.session)
		if s.outage {
			return nil, io.ErrUnexpectedEOF
		}
		if len(parts) == 4 && parts[3] == "release" {
			_, req := s.body(r, "release-request")
			if hold := s.beforeRelease; hold != nil {
				func() {
					s.mu.Unlock()
					defer s.mu.Lock()
					hold()
				}()
			}
			s.releases++
			if l.granted {
				s.change(l, "released", "client_release")
			} else {
				s.change(l, "cancelled", "client_cancel")
			}
			receipt := parse[object](s.b.t, encode(s.b.t, s.receipt))
			receipt["lease_id"], receipt["outcome"], receipt["seq"] = l.lease, req["outcome"], s.sequence(l)
			receipt["state"], receipt["end_reason"] = l.state, l.reason
			if !l.granted {
				receipt["usage"] = nil
			}
			return s.reply(r, http.StatusOK, "release-receipt", receipt)
		}
		// A long poll only wakes after a version change. The port's GET
		// remains independent of a watcher blocked in this call.
		if since := r.URL.Query().Get("since_rev"); since == fmt.Sprint(l.version) && r.URL.Query().Get("wait_s") != "" {
			s.mu.Unlock()
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
			s.mu.Lock()
			s.endOverdueWaits()
		}
		return s.leaseReply(r, http.StatusOK, l)
	}
	s.b.t.Errorf("unexpected broker request %s %s", r.Method, path)
	return nil, io.ErrUnexpectedEOF
}

type eventStream struct{ done <-chan struct{} }

func (s *eventStream) Read([]byte) (int, error) { <-s.done; return 0, io.EOF }
func (*eventStream) Close() error               { return nil }

func (s *wireServer) auth(r *http.Request, sid string) {
	if _, ok := s.sessions[sid]; !ok || r.Header.Get("Authorization") != "Bearer "+sessionSecret(sid) {
		s.b.t.Error("request did not use the reservation's session credential")
	}
}

func (s *wireServer) submit(r *http.Request) (*http.Response, error) {
	raw, req := s.body(r, "lease-request")
	key := req["request_id"].(string)
	t := s.b.t
	var sid string
	var pending int
	err := s.b.peer.QueryRowContext(r.Context(), `SELECT json_extract(broker_ref,'$.session_id'),broker_pending
FROM stage_runs WHERE json_extract(broker_ref,'$.request_id')=?`, key).Scan(&sid, &pending)
	if err != nil {
		t.Errorf("capacity send preceded the committed adapter intent: %v", err)
		return nil, err
	}
	s.auth(r, sid)
	// The worker never calls the manager's legacy Handle path. This bit
	// proves that the engine's own capacity pass drove the first request.
	want(t, pending, 1)
	s.submits = append(s.submits, submitRecord{session: sid, request: key, body: raw})
	if s.expired(sid) {
		return s.endedSession(r)
	}
	if s.outage || (s.loseReplies && s.neverReceive) {
		return nil, io.ErrUnexpectedEOF
	}
	index := sid + "/" + key
	l := s.byRequest[index]
	if l == nil {
		l = &reservation{request: req, lease: string(id(200 + len(s.byLease))), session: sid, state: s.initial, granted: s.initial == "granted", version: 1, enqueued: time.Now()}
		s.byRequest[index], s.byLease[l.lease] = l, l
	}
	if s.loseReplies {
		return nil, io.ErrUnexpectedEOF
	}
	return s.leaseReply(r, http.StatusCreated, l)
}

func (s *wireServer) expired(sid string) bool { return !s.sessions[sid].After(time.Now()) }

func (s *wireServer) endedSession(r *http.Request) (*http.Response, error) {
	return s.reply(r, http.StatusGone, "error", object{
		"code": "session_ended", "message": "fixture expiry", "session_end_reason": "ttl_elapsed",
	})
}

func (s *wireServer) body(r *http.Request, schema string) (string, object) {
	t := s.b.t
	t.Helper()
	want(t, r.Method, http.MethodPost)
	raw, err := io.ReadAll(r.Body)
	must(t, err)
	must(t, r.Body.Close())
	_, err = wire.Decode(schema+".schema.json", raw)
	must(t, err)
	return string(raw), parse[object](t, raw)
}

func (s *wireServer) reply(r *http.Request, status int, schema string, payload object) (*http.Response, error) {
	raw := encode(s.b.t, payload)
	if _, err := wire.Decode(schema+".schema.json", raw); err != nil {
		s.b.t.Errorf("fixture %s response: %v", schema, err)
		return nil, err
	}
	header := make(http.Header)
	header.Set(wire.VersionHeader, wire.WireVersion)
	header.Set("Content-Type", "application/json")
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

func (s *wireServer) leaseReply(r *http.Request, status int, l *reservation) (*http.Response, error) {
	if l == nil {
		return s.reply(r, http.StatusNotFound, "error", object{"code": "unknown_lease", "message": "never received"})
	}
	v := s.view(l)
	return s.reply(r, status, "lease", v)
}

func (s *wireServer) sequence(l *reservation) int {
	var n int
	_, err := fmt.Sscanf(l.lease[len(l.lease)-12:], "%x", &n)
	must(s.b.t, err)
	return n
}

func (s *wireServer) view(l *reservation) object {
	t := s.b.t
	t.Helper()
	template := s.granted
	if l.state == "queued" {
		template = s.queued
	}
	v := parse[object](t, encode(t, template))
	v["lease_id"], v["session_id"], v["seq"], v["rev"] = l.lease, l.session, s.sequence(l), l.version
	v["host_id"], v["tenant"], v["session_holder"], v["class"] = s.health["host_id"], "faro", "faro", "work"
	v["state"], v["request"], v["enqueued_at"] = l.state, l.request, "2000-01-01T00:00:00Z"
	if l.granted {
		v["granted_at"] = v["enqueued_at"]
	}
	if g, has := v["grant"].(object); has {
		g["threads"] = l.request["cpu_tokens"]
		env := g["env"].(object)
		env["HOSTRES_LEASE"], env["HOSTRES_CPU"], env["HOSTRES_MEM_MIB"] = l.lease, fmt.Sprint(l.request["cpu_tokens"]), fmt.Sprint(l.request["mem_mib"])
		env["HOSTRES_ENDPOINT"] = string(s.b.cfg.Hostres.Endpoint)
	}
	if l.confirmed != "" {
		v["confirmed_at"] = l.confirmed
	}
	if l.reason != "" {
		v["end_reason"] = l.reason
	}
	switch l.state {
	case "released", "expired", "revoked", "cancelled", "timed_out":
		delete(v, "grant")
		v["ended_at"], v["waited_ms"] = stamp(), 73
		if l.granted {
			v["usage"] = s.receipt["usage"]
		} else {
			delete(v, "granted_at")
		}
	}
	return v
}

// sessionLeases is a heartbeat's list of the session's non-terminal leases
// (heartbeat-response.schema.json), oldest first.
func (s *wireServer) sessionLeases(sid string) []any {
	leases := []any{}
	for _, l := range s.byLease {
		if l.session != sid || (l.state != "queued" && l.state != "granted" && l.state != "draining") {
			continue
		}
		leases = append(leases, object{"lease_id": l.lease, "seq": s.sequence(l), "state": l.state, "rev": l.version})
	}
	slices.SortFunc(leases, func(a, b any) int { return a.(object)["seq"].(int) - b.(object)["seq"].(int) })
	return leases
}

func (s *wireServer) change(l *reservation, state, reason string) {
	if l.state != state {
		l.state, l.reason, l.version = state, reason, l.version+1
	}
}

func (s *wireServer) leaseFor(j contract.Job) *reservation {
	ref := parse[object](s.b.t, read(s.b.t, string(j.Paths.RunDir)+"/lease.json"))
	return s.byLease[ref["lease_id"].(string)]
}

// This is the slots launcher's confirm boundary. The adapter must supply the
// launcher and its environment before this fake permits worker exec to enter.
func (s *wireServer) confirm(j contract.Job) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leaseFor(j)
	if s.refuseEntry != 0 {
		if s.refuseEntry == wire.ExitLeaseLost {
			s.change(l, "revoked", "operator_revoke")
		}
		return s.refuseEntry
	}
	if l.state != "granted" {
		return wire.ExitLeaseLost
	}
	if l.confirmed == "" {
		l.confirmed = stamp()
		l.version++
	}
	return 0
}

func (s *wireServer) endAll(state, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.byLease {
		switch {
		case l.state == "queued" && state == "expired":
			s.change(l, "cancelled", reason)
		case l.state == "granted" || l.state == "queued" || l.state == "draining":
			s.change(l, state, reason)
		}
	}
}

// endOverdueWaits times out every lease queued for its request's wait_timeout_s; one without it waits without bound.
func (s *wireServer) endOverdueWaits() {
	for _, l := range s.byLease {
		limit, bounded := l.request["wait_timeout_s"].(float64)
		if l.state == "queued" && bounded && time.Since(l.enqueued) >= time.Duration(limit)*time.Second {
			s.change(l, "timed_out", "wait_timeout")
		}
	}
}

// grantQueued grants every queued lease, and each later request at once.
func (s *wireServer) grantQueued() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initial = "granted"
	for _, l := range s.byLease {
		if l.state == "queued" {
			l.granted = true
			s.change(l, "granted", "")
		}
	}
}

func (s *wireServer) expireSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sid := range s.sessions {
		s.sessions[sid] = time.Now()
	}
}
