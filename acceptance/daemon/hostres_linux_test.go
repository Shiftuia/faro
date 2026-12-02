package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	wire "github.com/Shiftuia/hostres/contractv1"
)

const fixtureTenantToken = "11112222333344445555666677778888"

// Step 10b AC-2 and AC-4, X-49. The shipped command speaks to hostres over its
// Unix socket and serves no model proxy of its own.
func TestServeHostresOverUnix(t *testing.T) {
	f := newFixture(t)
	socket := filepath.Join(f.dir, "hostres.sock")
	credential := filepath.Join(f.dir, "state", "broker-credential")
	sessions := filepath.Join(f.dir, "state", "hostres-sessions.json")
	model := filepath.Join(f.dir, "model.sock")
	put(t, credential, []byte(fixtureTenantToken+"\n"))
	f.cfg["broker"] = "hostres"
	f.cfg["hostres"] = document{
		"endpoint": (&url.URL{Scheme: "unix", Path: socket}).String(), "contract": "hostres.v1",
		"tenant_token_file": credential, "sessions_file": sessions,
		"session_ttl_s": 300, "timeout_s": 2, "alert_after_s": 120,
	}
	f.writeConfig(t)
	// A fresh store has no unit to recover. Limit Podman to an empty inventory.
	must(t, os.WriteFile(filepath.Join(f.dir, "bin", "podman"), []byte("#!/bin/sh\n[ \"$1\" = ps ] || exit 125\nprintf '[]\\n'\n"), 0700))
	must(t, os.WriteFile(filepath.Join(f.dir, "bin", "hostres"), []byte("#!/bin/sh\nexit 97\n"), 0700))
	open := serveFixtureHostres(t, socket)
	p := start(t, faroBinary, f,
		"FARO_AGENT_IMAGE=localhost/faro@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"FARO_MODEL_PROXY_SOCKET="+model,
		"DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(f.dir, "no-user-bus.sock"),
	)
	p.awaitUnix(t, f.socket)
	p.await(t, "hostres session negotiation and durable session file over the configured Unix socket", func(_ context.Context) bool {
		select {
		case <-open:
		default:
			return false
		}
		_, err := os.Stat(sessions)
		return err == nil
	})
	// X-49: each run's payload serves its own model proxy, so the daemon binds
	// none, even where its unit still names the retired socket setting.
	if _, err := os.Lstat(model); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("faro serve bound a model proxy socket at %s: %v", model, err)
	}
	p.terminate(t)
}

func serveFixtureHostres(t *testing.T, socket string) <-chan struct{} {
	t.Helper()
	health := hostresHealth()
	_, err := wire.Decode("health.schema.json", []byte(health))
	must(t, err)
	var healthDoc map[string]any
	must(t, json.Unmarshal([]byte(health), &healthDoc))
	metrics := jsonBytes(t, brokertest.EmptyMetrics(healthDoc))
	_, err = wire.Decode("metrics.schema.json", metrics)
	must(t, err)
	_, err = wire.Decode("session.schema.json", []byte(hostresSession))
	must(t, err)
	ln, err := net.Listen("unix", socket)
	must(t, err)
	opened := make(chan struct{})
	var openOnce sync.Once
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.VersionHeader, wire.WireVersion)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get(wire.VersionHeader) != wire.WireVersion {
			t.Error("Faro omitted the pinned hostres wire header")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/health":
			_, _ = io.WriteString(w, health)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/metrics":
			_, _ = w.Write(metrics)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			var request map[string]any
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
				request["tenant_token"] != fixtureTenantToken || request["tenant"] != "faro" ||
				request["holder"] != "faro" || request["ttl_s"] != float64(300) || request["bind_peer"] != false {
				t.Error("Faro sent an invalid session-open request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, hostresSession)
			openOnce.Do(func() { close(opened) })
		case r.Method == http.MethodGet && r.URL.Path == "/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	t.Cleanup(func() {
		must(t, server.Close())
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("fixture hostres HTTP server: %v", err)
		}
	})
	return opened
}

func hostresHealth() string {
	return fmt.Sprintf(`{"status":"ok","contract_version":{"major":%d,"minor":%d,"patch":%d},
"host_id":"fixture-host","mode":"cgroup","instance_id":"0193a5c0-0000-7000-8000-000000000003",
"recovering":false,"started_at":"2026-11-26T08:00:00.000Z","checks":[]}`,
		wire.ContractMajor, wire.ContractMinor, wire.ContractPatch)
}

const hostresSession = `{"session_id":"0193a5d0-0001-7000-8000-00000000fa20","secret":"0123456789abcdef0123456789abcdef",
"host_id":"fixture-host","tenant":"faro","holder":"faro","ttl_s":300,"bind_peer":false,"state":"active",
"opened_at":"2026-11-26T09:00:00.000Z","expires_at":"2026-11-26T09:05:00.000Z"}`
