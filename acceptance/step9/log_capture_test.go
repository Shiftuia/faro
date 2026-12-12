package step9_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
)

// logCapture holds every record the default logger receives while a test runs.
type logCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

// captureLog makes a fresh logCapture the default logger's handler until the test ends.
func captureLog(t *testing.T) *logCapture {
	t.Helper()
	h := &logCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return h
}

func (h *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *logCapture) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *logCapture) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *logCapture) WithGroup(string) slog.Handler { return h }
