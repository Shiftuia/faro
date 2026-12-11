package step12_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
)

// Task 1536: `faro quota` prints GET /v1/quota unchanged; `faro account signed-in ID` posts the owner's signed-in
// write for that account and prints its answer; a refusal exits 1 naming its code, and a usage error sends nothing
// and exits 2.
func TestCLIQuotaAndSignedIn(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	j := admitted(t, f, e, submit(t, f.writes(e), "cli-signed-in"))
	now = instant(minute)
	endAt(t, f, e, j, minute, auth, nil)
	reads := f.reads(at(minute))
	l := &loopback{h: writeAndRead{w: f.writes(e), r: reads}}

	status, out, errOut := run(t, l, token, "quota")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "GET /v1/quota")
	want(t, canon(t, []byte(out)), canon(t, get(t, reads, "/v1/quota", token).Body.Bytes()))

	l.seen = nil
	status, out, errOut = run(t, l, token, "account", "signed-in", "codex-a")
	if status != 0 || errOut != "" {
		t.Fatalf("faro account signed-in codex-a: status %d, stderr %q", status, errOut)
	}
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "POST /v1/quota/codex-a/signed-in")
	if _, err := decodeAccepted(out); err != nil {
		t.Fatalf("faro account signed-in printed %q: %v", out, err)
	}
	want(t, openSignedOut(t, f), "")

	status, _, errOut = run(t, l, token, "account", "signed-in", "codex-a")
	want(t, status, 1)
	want(t, strings.Contains(errOut, "invalid_transition"), true)

	for _, args := range [][]string{
		{"account", "signed-in"}, {"account", "signed-in", "codex-a", "codex-b"}, {"account", "signed-in", "--reason", "x"},
		{"quota", "codex-a"},
	} {
		l.seen = nil
		status, _, errOut := run(t, l, token, args...)
		if status != 2 || errOut == "" || len(l.seen) != 0 {
			t.Errorf("faro %s: status %d, stderr %q, %d requests; want a usage error sending nothing",
				strings.Join(args, " "), status, errOut, len(l.seen))
		}
	}
}
