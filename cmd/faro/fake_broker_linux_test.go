//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"
)

const (
	testHostresToken   = "11112222333344445555666677778888"
	testHostresSecret  = "0123456789abcdef0123456789abcdef"
	testHostresSession = "0193a5d0-0001-7000-8000-00000000fa20"
	testHostresLease   = "0193a5d0-0001-7000-8000-00000000fa21"
	testLeasePath      = "/v1/leases/" + testHostresLease
	testBrokerTime     = "2026-11-26T09:00:00.000Z"
	testWireHeader     = "Hostres-Contract"
)

type fakeBrokerSocket struct {
	t                   *testing.T
	endpoint            string
	mode                string
	maxMiB              int
	mu                  sync.Mutex
	request             map[string]any
	confirmed, released bool
	stream              http.HandlerFunc
	head                *int
}

func startFakeBroker(t *testing.T, socket string) {
	t.Helper()
	startFakeBrokerWithFeed(t, socket, nil, nil)
}

func startFakeBrokerWithFeed(t *testing.T, socket string, head *int, stream http.HandlerFunc) {
	t.Helper()
	fake := &fakeBrokerSocket{mode: "cgroup", stream: stream, head: head}
	fake.listen(t, socket)
}

func (b *fakeBrokerSocket) listen(t *testing.T, socket string) {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	fixtureMust(t, err)
	b.t, b.endpoint = t, "unix://"+socket
	srv := &http.Server{Handler: b, ReadHeaderTimeout: liveWait(t)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { fixtureMust(t, srv.Close()) })
}

func (b *fakeBrokerSocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(testWireHeader, "1.0")
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get(testWireHeader) != "1.0" {
		b.t.Error("missing pinned broker wire header")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/events" {
		if b.stream != nil {
			b.stream(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/metrics":
		classes := map[string]any{}
		for _, class := range []string{"interactive", "prod", "work", "bg"} {
			classes[class] = map[string]int{"queued": 0, "charged": 0, "granted": 0, "timed_out": 0}
		}
		b.reply(w, http.StatusOK, map[string]any{
			"host_id": "fixture-host", "mode": b.mode, "instance_id": testInstance,
			"started_at": testBrokerTime, "now": testBrokerTime, "last_event_seq": b.head,
			"classes": classes, "alerts": map[string]int{},
			"capacity": map[string]any{"cpu_capacity_tokens": 4, "cpu_charged_tokens": 0, "mem_budget_mib": 2048, "mem_charged_mib": 0, "gpu_held": false},
		})
	case "GET /v1/health":
		b.reply(w, http.StatusOK, map[string]any{
			"status": "ok", "contract_version": map[string]int{"major": 2, "minor": 0, "patch": 1},
			"host_id": "fixture-host", "mode": b.mode, "instance_id": testInstance,
			"started_at": testBrokerTime, "recovering": false, "checks": []any{},
		})
	case "GET /v1/status":
		b.reply(w, http.StatusOK, map[string]any{
			"host_id": "fixture-host", "mode": b.mode, "instance_id": testInstance,
			"boot_id": "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b", "now": testBrokerTime, "recovering": false,
			"contract_version": map[string]int{"major": 2, "minor": 0, "patch": 1},
			"switches":         []any{}, "leases": []any{}, "unleased_slices": []any{}, "psi": nil,
			"capacity": map[string]any{
				"cpu": map[string]int{"capacity_tokens": 4, "charged_tokens": 0, "free_tokens": 4},
				"mem": map[string]int{"total_mib": 2048, "reserve_mib": 0, "budget_mib": 2048, "charged_mib": 0, "free_mib": 2048, "available_mib": 2048},
				"gpu": map[string]any{"present": false, "render_minor": nil, "holder_lease_id": nil, "lock_delay_until": nil,
					"scan": map[string]any{"scan_scope": "unavailable", "scanned_at": nil, "unleased": []any{}}},
			},
		})
	case "POST /v1/sessions":
		var open struct {
			TenantToken string `json:"tenant_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&open); err != nil || open.TenantToken != testHostresToken {
			b.t.Error("wrong broker session open request")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b.reply(w, http.StatusCreated, map[string]any{
			"session_id": testHostresSession, "secret": testHostresSecret, "host_id": "fixture-host",
			"tenant": "faro", "holder": "faro", "ttl_s": 300, "bind_peer": false, "state": "active",
			"opened_at": testBrokerTime, "expires_at": "2026-11-26T09:05:00.000Z",
		})
	case "POST /v1/sessions/" + testHostresSession + "/heartbeat":
		if !b.authorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b.reply(w, http.StatusOK, map[string]any{
			"session_id": testHostresSession, "state": "active", "ttl_s": 300,
			"expires_at": "2026-11-26T09:05:00.000Z", "leases": []any{},
		})
	case "POST /v1/leases":
		var submitted map[string]any
		if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil || submitted["request_id"] == nil || !b.authorized(r) {
			b.t.Error("invalid lease submit")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if b.request != nil && submitted["request_id"] != b.request["request_id"] {
			b.t.Error("fixture received an unexpected second lease")
			w.WriteHeader(http.StatusConflict)
			return
		}
		b.request = submitted
		b.reply(w, http.StatusOK, b.view())
	case "GET " + testLeasePath, "GET /v1/sessions/" + testHostresSession + "/lease":
		if b.request == nil || !b.authorized(r) {
			b.reply(w, http.StatusNotFound, map[string]string{"code": "unknown_lease", "message": "fixture has no lease"})
			return
		}
		b.reply(w, http.StatusOK, b.view())
	case "POST " + testLeasePath + "/confirm":
		if b.request == nil || !b.authorized(r) || b.released {
			w.WriteHeader(http.StatusConflict)
			return
		}
		b.confirmed = true
		b.reply(w, http.StatusOK, b.view())
	case "POST " + testLeasePath + "/release":
		if b.request == nil || !b.authorized(r) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		replay := b.released
		b.released = true
		b.reply(w, http.StatusOK, map[string]any{
			"lease_id": testHostresLease, "seq": 1, "state": "released", "end_reason": "client_release",
			"outcome": "abandoned", "replay": replay, "waited_ms": 0, "wait_ms_by_reason": map[string]int{}, "usage": fakeBrokerUsage(),
		})
	default:
		b.t.Errorf("unexpected broker request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (b *fakeBrokerSocket) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+testHostresSecret
}

func (b *fakeBrokerSocket) reply(w http.ResponseWriter, status int, body any) {
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		b.t.Logf("fixture broker reply failed: %v", err)
	}
}

func (b *fakeBrokerSocket) view() map[string]any {
	view := map[string]any{
		"lease_id": testHostresLease, "seq": 1, "host_id": "fixture-host", "session_id": testHostresSession,
		"tenant": "faro", "session_holder": "faro", "class": b.request["class"], "state": "granted", "rev": 1,
		"request": b.request, "enqueued_at": testBrokerTime, "granted_at": testBrokerTime, "waited_ms": 0, "wait_ms_by_reason": map[string]int{},
	}
	if b.confirmed {
		view["confirmed_at"], view["rev"] = testBrokerTime, 2
	}
	if b.released {
		view["state"], view["rev"] = "released", 3
		view["end_reason"], view["outcome"], view["ended_at"], view["usage"] = "client_release", "abandoned", testBrokerTime, fakeBrokerUsage()
		return view
	}
	cpu, _ := b.request["cpu_tokens"].(float64)
	mem, _ := b.request["mem_mib"].(float64)
	threads := strconv.Itoa(max(int(cpu), 1))
	grant := map[string]any{
		"mode": b.mode, "slice": testSlice, "cpu_weight": 100, "mem_high_mib": int(mem), "mem_max_mib": int(mem),
		"threads": max(int(cpu), 1), "env": map[string]string{
			"HOSTRES_LEASE": testHostresLease, "HOSTRES_SLICE": testSlice, "HOSTRES_CPU": strconv.Itoa(int(cpu)),
			"HOSTRES_MEM_MIB": strconv.Itoa(int(mem)), "HOSTRES_GPU": "none", "HOSTRES_ENDPOINT": b.endpoint,
			"OMP_NUM_THREADS": threads, "OPENBLAS_NUM_THREADS": threads, "MKL_NUM_THREADS": threads, "NUMEXPR_MAX_THREADS": threads,
		},
	}
	if b.mode == "slots" {
		grant["slice"], grant["cpu_weight"], grant["mem_high_mib"], grant["mem_max_mib"] = nil, nil, nil, nil
		delete(grant["env"].(map[string]string), "HOSTRES_SLICE")
	} else if b.maxMiB != 0 {
		grant["mem_max_mib"] = b.maxMiB
	}
	view["grant"] = grant
	return view
}

func fakeBrokerUsage() map[string]any {
	return map[string]any{
		"measured": true, "wall_ms": 100, "cpu_usec": 1000, "mem_peak_bytes": 1024,
		"cpu_pressure_some_usec": 0, "mem_pressure_some_usec": 0,
		"mem_high_events": 0, "mem_max_events": 0, "mem_oom_kills": 0,
	}
}

func confirmFakeGrant(ctx context.Context, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fixture"+testLeasePath+"/confirm", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+testHostresSecret)
	req.Header.Set(testWireHeader, "1.0")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("fixture hostres exec confirmation: HTTP %d", response.StatusCode)
	}
	return nil
}
