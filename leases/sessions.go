package leases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

const (
	tenant        = "faro"
	defaultTTLSec = 300
)

type session struct {
	ID     contract.UUID `json:"session_id"`
	Secret string        `json:"secret"`
}

// sessionsFile is the on-disk document of config hostres.sessions_file.
type sessionsFile struct {
	Current  session   `json:"current"`
	Retiring []session `json:"retiring"`
}

// loadSessions reads the sessions file. A missing file is a first start; anything
// unreadable fails closed and is left as it is, since it may hold live secrets.
func (m *Manager) loadSessions() error {
	raw, err := os.ReadFile(string(m.cfg.SessionsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("leases: sessions file: %w", err)
	}
	var file sessionsFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return fmt.Errorf("leases: corrupt sessions file: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("leases: corrupt sessions file: trailing data")
	}
	for _, s := range append(slices.Clone(file.Retiring), file.Current) {
		if s.ID == "" || s.Secret == "" {
			return errors.New("leases: corrupt sessions file: incomplete session")
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.file = file
	return nil
}

// save replaces the sessions file and then the in-memory copy; mu is held.
func (m *Manager) save(file sessionsFile) error {
	raw, err := json.Marshal(file)
	if err != nil {
		return fmt.Errorf("leases: encode sessions: %w", err)
	}
	if err := writeAtomic(string(m.cfg.SessionsFile), raw); err != nil {
		return fmt.Errorf("leases: sessions file: %w", err)
	}
	m.file = file
	return nil
}

// writeAtomic replaces path through a synced 0600 temp file and a rename.
func writeAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

// currentSession returns the current session and whether it can still submit.
func (m *Manager) currentSession() (session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.file.Current
	return s, s.ID != "" && !m.dead[s.ID]
}

// live reports whether id is the current session and not known to have ended.
func (m *Manager) live(id contract.UUID) bool {
	current, ok := m.currentSession()
	return ok && current.ID == id
}

// hold returns the secret of a session and keeps it in the file until release.
func (m *Manager) hold(id contract.UUID) (secret string, release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range append(slices.Clone(m.file.Retiring), m.file.Current) {
		if s.ID != id || id == "" {
			continue
		}
		m.holds[id]++
		return s.Secret, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.holds[id]--; m.holds[id] == 0 {
				delete(m.holds, id)
			}
		}, true
	}
	return "", nil, false
}

// endSession records that hostres ended a session and asks for its successor.
func (m *Manager) endSession(id contract.UUID) {
	m.mu.Lock()
	m.dead[id] = true
	m.mu.Unlock()
	select {
	case m.rotate <- struct{}{}:
	default:
	}
}

// keepSession resumes or opens the session, heartbeats it every TTL/3 and opens
// a successor when it ends. A transient failure retries with the same secret.
func (m *Manager) keepSession(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var interval, delay time.Duration
	ready := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.rotate:
			if _, ok := m.currentSession(); ok {
				continue
			}
		case <-timer.C:
		}
		ttl, err := m.renew(ctx)
		switch {
		case err == nil:
			interval, delay = time.Duration(ttl)*time.Second/3, 0
			timer.Reset(interval)
			if !ready {
				ready = true
				close(m.ready)
			}
			m.notify()
		case errors.Is(err, errSessionEnded):
			timer.Reset(0)
		default:
			report(ctx, "hostres_session_failed", err)
			delay = nextDelay(delay)
			if interval > 0 {
				delay = min(delay, interval)
			}
			timer.Reset(delay)
		}
	}
}

// renew heartbeats the current session, or opens one when there is none to use,
// and returns the session's TTL in seconds.
func (m *Manager) renew(ctx context.Context) (int, error) {
	current, ok := m.currentSession()
	if !ok {
		return m.open(ctx)
	}
	reply, _, err := send[contractv1.HeartbeatResponse](ctx, m, request{
		method: http.MethodPost, path: "/v1/sessions/" + string(current.ID) + "/heartbeat", secret: current.Secret,
		body: map[string]any{}, bodySchema: "heartbeat-request.schema.json", reply: "heartbeat-response.schema.json",
	})
	if answered(err, contractv1.ErrorCodeSessionEnded) || answered(err, contractv1.ErrorCodeUnknownSession) {
		m.endSession(current.ID)
		return 0, errSessionEnded
	}
	if err != nil {
		return 0, err
	}
	return reply.TTLS, nil
}

// open opens a new session and moves the previous one to retiring.
func (m *Manager) open(ctx context.Context) (int, error) {
	token, err := os.ReadFile(string(m.cfg.TenantTokenFile))
	if err != nil {
		return 0, fmt.Errorf("leases: tenant token: %w", err)
	}
	ttl := m.cfg.SessionTtlS
	if ttl == 0 {
		ttl = defaultTTLSec
	}
	reply, _, err := send[contractv1.SessionView](ctx, m, request{
		method: http.MethodPost, path: "/v1/sessions",
		body: map[string]any{
			"tenant": tenant, "tenant_token": strings.TrimSpace(string(token)), "holder": tenant,
			"ttl_s": ttl, "bind_peer": false,
		},
		bodySchema: "session-open.schema.json", reply: "session.schema.json",
	})
	if err != nil {
		return 0, err
	}
	if reply.Secret == nil {
		return 0, errors.New("leases: hostres opened a session without a secret")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := sessionsFile{
		Current:  session{ID: contract.UUID(reply.SessionID), Secret: string(*reply.Secret)},
		Retiring: slices.Clone(m.file.Retiring),
	}
	if m.file.Current.ID != "" {
		next.Retiring = append(next.Retiring, m.file.Current)
	}
	return reply.TTLS, m.save(next)
}

// retire drops every retiring secret that no request holds and no run needs.
func (m *Manager) retire(ctx context.Context) error {
	m.mu.Lock()
	var idle []contract.UUID
	for _, s := range m.file.Retiring {
		if m.holds[s.ID] == 0 {
			idle = append(idle, s.ID)
		}
	}
	m.mu.Unlock()
	if len(idle) == 0 {
		return nil
	}
	return m.state.RetireHostresSessions(ctx, idle, func(free []contract.UUID) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		next := sessionsFile{Current: m.file.Current, Retiring: slices.DeleteFunc(slices.Clone(m.file.Retiring),
			func(s session) bool { return slices.Contains(free, s.ID) && m.holds[s.ID] == 0 })}
		return m.save(next)
	})
}
