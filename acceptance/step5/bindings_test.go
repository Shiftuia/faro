package step5_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A store wrapper of a checked-in query delegates to its sqlc binding. That every
// query has a current binding, its row struct included, is sqlc diff's check in
// make check.
func TestSQLCBindings(t *testing.T) {
	root := filepath.Join("..", "..")
	calls := storeCalls(t)
	files, err := filepath.Glob(filepath.Join(root, "db", "queries", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no query files under db/queries: %v", err)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if name, ok := strings.CutPrefix(line, "-- name: "); ok {
				fields := strings.Fields(name)
				if len(fields) != 2 {
					t.Fatalf("malformed SQL annotation %q", line)
				}
				method := "." + fields[0]
				// A store wrapper may validate or adapt a result, but it must delegate
				// to the binding. Promoted and directly generated methods need no wrapper.
				if _, wrapped := calls[method]; wrapped && !reachesCall(calls, method, method, map[string]bool{}) {
					t.Errorf("store.%s does not call its sqlc binding", fields[0])
				}
			}
		}
	}
}
