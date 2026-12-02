package step7_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	leases "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

const hostresModule = "github.com/Shiftuia/hostres"

func buildSlotsDaemon(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := osexec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOTOOLCHAIN=local",
			"GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("offline hostres build, go %s: %v\n%s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Build with the pinned module's own checksums for its daemon-only dependencies.
	var pinned struct {
		Dir, Version string
		Replace      *json.RawMessage
	}
	must(t, json.Unmarshal([]byte(run(".", "list", "-mod=readonly", "-m", "-json", hostresModule)), &pinned))
	if pinned.Dir == "" || pinned.Version == "" || pinned.Replace != nil {
		t.Fatal("hostres must be built from Faro's unreplaced module pin in the Go module cache")
	}
	binary := filepath.Join(t.TempDir(), "hostres")
	run(pinned.Dir, "build", "-mod=readonly", "-buildvcs=false", "-o", binary, hostresModule+"/cmd/hostres")
	return binary
}

type slotsDaemon struct {
	binary, configDir, runtimeDir string
	client, admin                 *http.Transport
}

func newSlotsDaemon(t *testing.T, binary string) *slotsDaemon {
	t.Helper()
	// Avoid adding the test name to the short TMPDIR used by the merge gate.
	runtimeDir, err := os.MkdirTemp("", "faro-slots-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(runtimeDir)) })
	d := &slotsDaemon{binary: binary, configDir: t.TempDir(), runtimeDir: runtimeDir,
		client: slotsSocket(filepath.Join(runtimeDir, "hostres", "hostres.sock")),
		admin:  slotsSocket(filepath.Join(runtimeDir, "hostres", "admin.sock"))}
	t.Cleanup(d.client.CloseIdleConnections)
	t.Cleanup(d.admin.CloseIdleConnections)
	must(t, os.Mkdir(filepath.Join(d.configDir, "hostres"), 0700))
	must(t, os.WriteFile(filepath.Join(d.configDir, "hostres", "hostres.toml"),
		[]byte("mode = \"slots\"\nhost_id = \""+host+"\"\nmem_reserve_mib = 0\nmem_live_floor_mib = 0\n"), 0600))
	return d
}

func slotsSocket(socket string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dial net.Dialer
		return dial.DialContext(ctx, "unix", socket)
	}}
}

func (d *slotsDaemon) start(t *testing.T) (string, func()) {
	t.Helper()
	stateDir := t.TempDir()
	tokenDir := filepath.Join(stateDir, "hostres", "tokens")
	must(t, os.MkdirAll(tokenDir, 0700))
	must(t, os.WriteFile(filepath.Join(tokenDir, "faro"), []byte(tenantToken), 0600))

	cmd := osexec.Command(d.binary, "daemon")
	cmd.Env = []string{"XDG_CONFIG_HOME=" + d.configDir, "XDG_STATE_HOME=" + stateDir,
		"XDG_RUNTIME_DIR=" + d.runtimeDir}
	logPath := filepath.Join(stateDir, "daemon.log")
	logFile, err := os.Create(logPath)
	must(t, err)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	err = cmd.Start()
	closeErr := logFile.Close()
	if err != nil {
		must(t, errors.Join(err, closeErr))
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		d.client.CloseIdleConnections()
		d.admin.CloseIdleConnections()
		err := cmd.Process.Signal(syscall.SIGTERM)
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		select {
		case err = <-done:
			if err != nil {
				t.Errorf("slots daemon exit: %v\n%s", err, read(t, logPath))
			}
		case <-time.After(7 * time.Second):
			killErr := cmd.Process.Kill()
			waitErr := <-done
			t.Errorf("slots daemon did not shut down on SIGTERM: kill=%v wait=%v\n%s", killErr, waitErr, read(t, logPath))
		}
		d.client.CloseIdleConnections()
		d.admin.CloseIdleConnections()
	}
	t.Cleanup(stop)
	must(t, closeErr)

	client := &http.Client{Transport: d.client, Timeout: time.Second}
	var health struct {
		Status     string
		Mode       string
		Instance   string `json:"instance_id"`
		Recovering bool
	}
	if !awaitSlots(t.Context(), func(ctx context.Context) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://hostres/v1/health", nil)
		must(t, err)
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&health) == nil &&
			health.Instance != "" && health.Status == "ok" && !health.Recovering
	}) {
		t.Fatalf("slots daemon did not report healthy and recovered at /v1/health\n%s", read(t, logPath))
	}
	equal(t, health.Mode, "slots")
	return health.Instance, stop
}

func slotsHTTP[T any](t *testing.T, transport http.RoundTripper, method, path, secret, body string, status int) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var payload io.Reader
	if body != "" {
		payload = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://hostres"+path, payload)
	must(t, err)
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := transport.RoundTrip(req)
	must(t, err)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d", method, path, resp.StatusCode, status)
	}
	var reply T
	must(t, json.NewDecoder(resp.Body).Decode(&reply))
	return reply
}

func awaitSlots(parent context.Context, ready func(context.Context) bool) bool {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !ready(ctx) {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
	return true
}

func slotsWait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	if !awaitSlots(t.Context(), func(context.Context) bool { return ready() }) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

func slotsReceive[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(12 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

type slotsHarness struct {
	*fixture
	daemon *slotsDaemon
	port   broker.Broker
	hook   atomic.Pointer[roundTrip]
}

func newSlotsHarness(t *testing.T, daemon *slotsDaemon) *slotsHarness {
	t.Helper()
	// The worker is modeled by event reports. Use the light profile to keep
	// real admission assertions independent of multi-GiB agent reservations.
	var research contract.WorkType
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &research))
	entry := slices.IndexFunc(research.Stages, func(stage contract.WorkTypeStage) bool { return stage.ID == research.Entry })
	if entry == -1 {
		t.Fatal("research fixture is missing its entry stage")
	}
	research.Stages[entry].ResourceProfile = contract.ResourceClassLight
	s := &slotsHarness{fixture: setupWithDeclaration(t, time.Now, store.MigrateUp, []byte(encode(t, research))), daemon: daemon}
	s.cfg.Hostres.Endpoint = contract.Endpoint("unix://" + filepath.Join(daemon.runtimeDir, "hostres", "hostres.sock"))
	s.cfg.Hostres.TimeoutS = 2
	s.cfg.Hostres.AlertAfterS = 0
	s.cfg.Hostres.SessionTtlS = 300
	port := &adapterPort{}
	s.wirePort(port)
	manager := leases.New(leases.StateFor(s.engine), s.cfg, roundTrip(func(req *http.Request) (*http.Response, error) {
		if hook := s.hook.Load(); hook != nil {
			return (*hook)(req)
		}
		return daemon.client.RoundTrip(req)
	}))
	port.Broker, s.port = manager, manager
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- manager.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		err := slotsReceive(t, "adapter shutdown", done)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("adapter exited with %v", err)
		}
	})
	s.waitSession(t, "")
	return s
}

func (s *slotsHarness) waitSession(t *testing.T, previous string) session {
	t.Helper()
	var got session
	slotsWait(t, "Faro session", func() bool {
		if _, err := os.Stat(string(s.cfg.Hostres.SessionsFile)); errors.Is(err, os.ErrNotExist) {
			return false
		}
		got = s.sessions(t).Current
		return got.ID != "" && got.ID != previous
	})
	return got
}

type slotsLease struct {
	ID    string `json:"lease_id"`
	State string `json:"state"`
	Rev   int    `json:"rev"`
}

func slotsBuffer(resp *http.Response) (slotsLease, error) {
	raw, err := io.ReadAll(resp.Body)
	err = errors.Join(err, resp.Body.Close())
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var view slotsLease
	if err == nil {
		err = json.Unmarshal(raw, &view)
	}
	return view, err
}

func (s *slotsHarness) intercept(fn roundTrip) { s.hook.Store(&fn) }

func (s *slotsHarness) pass(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	err := s.engine.ReconcileCapacity(ctx)
	if err != nil && !errors.Is(err, broker.ErrUnavailable) {
		t.Fatal(err)
	}
}

func (s *slotsHarness) lease(t *testing.T, cmd contract.CommandRecord) string {
	t.Helper()
	return value[string](t, s.peer, "SELECT json_extract(broker_ref,'$.lease_id') FROM stage_runs WHERE id=?", *cmd.StageRunID)
}

func (s *slotsHarness) switchCPU(t *testing.T, n int) {
	t.Helper()
	slotsHTTP[object](t, s.daemon.admin, http.MethodPost, "/v1/admin/switches", "",
		fmt.Sprintf(`{"key":"cpu_capacity_tokens","value":%d,"actor":"acceptance","reason_code":"capacity_change"}`, n), http.StatusOK)
}
