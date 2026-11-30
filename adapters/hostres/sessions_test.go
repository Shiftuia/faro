package hostres

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A process that stops between a history reset and the next session must start
// again; a file that merely lost its current session still fails closed.
func TestLoadSessionsAfterReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	cfg := contract.Config{Hostres: &contract.ConfigHostres{SessionsFile: contract.AbsPath(path)}}
	if err := New(nil, cfg, nil).save(sessionsFile{HistoryGen: 1}); err != nil {
		t.Fatal(err)
	}
	if err := New(nil, cfg, nil).loadSessions(); err != nil {
		t.Fatalf("sessions file left by a reset: %v", err)
	}
	for _, corrupt := range []string{
		`{}`,
		`{"current":{"session_id":"","secret":""},"retiring":[{"session_id":"s","secret":""}],"history_gen":1}`,
		`{"current":{"session_id":"s","secret":""},"retiring":null,"history_gen":1}`,
	} {
		if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := New(nil, cfg, nil).loadSessions(); err == nil {
			t.Errorf("loaded the incomplete sessions file %s", corrupt)
		}
	}
}
