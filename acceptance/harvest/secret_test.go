package harvest_test

// A secret refusal names where the scanner found each secret and by which rule, never the secret: seen 2026-12-10 on
// video-studio task 6340, whose refusal named nothing, so the owner re-ran gitleaks by hand to find a false positive.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// privateKey is a key-shaped fake in gitleaks' own fixture style: a PEM block with a 64-character body line, no
// real key.
func privateKey() (string, string) {
	body := strings.Repeat("MIIEpAIBAAKCAQEA1c7fakeFAKEfake0123456789abcdefABCDEF", 2)[:64]
	return "-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n" + body + "\n-----END RSA PRIVATE KEY-----", body
}

// incidentFile is where task 6340's agent wrote the false positive.
const incidentFile = "studio/tests/fixtures/faro-v0.44.0/SOURCE.json"

// incidentSource is task 6340's false positive: a fixture's SOURCE.json whose sha256 digests are keyed by file
// paths containing "api", which gitleaks' generic-api-key rule reports on lines 8 to 10. The digests are computed
// here, so this source holds none of them; it returns the file and its digests.
func incidentSource() (string, []string) {
	var b strings.Builder
	b.WriteString("{\n  \"source\": \"faro\",\n  \"version\": \"v0.44.0\",\n" +
		"  \"commit\": \"fbf2168a3d9671446a1184c7ed4bbc82beb54e75\",\n  \"generated\": \"2026-12-10\",\n" +
		"  \"note\": \"digests of the copied files\",\n  \"files\": {\n")
	names := []string{"api/openapi.yaml", "api_client.go", "apikey_test.go"}
	digests := make([]string, len(names))
	for i, name := range names {
		sum := sha256.Sum256([]byte("fixture bytes of " + name))
		digests[i] = hex.EncodeToString(sum[:])
		sep := ","
		if i == len(names)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "    %q: %q%s\n", name, digests[i], sep)
	}
	b.WriteString("  }\n}\n")
	return b.String(), digests
}

// incidentFindings is what gitleaks reports on incidentSource at incidentFile.
var incidentFindings = []contract.SecretFinding{
	{File: incidentFile, StartLine: 8, RuleID: "generic-api-key"},
	{File: incidentFile, StartLine: 9, RuleID: "generic-api-key"},
	{File: incidentFile, StartLine: 10, RuleID: "generic-api-key"},
}

func TestHarvestRefusesASecretInContentOrMessage(t *testing.T) {
	block, body := privateKey()
	source, digests := incidentSource()
	// keyMessage is the worker's message with the key on its third line.
	keyMessage := "Fixture change\n\n" + block + "\n\nFaro-Run: " + string(run) + "\n"
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, f fixture, req *harvest.Request)
		// want is the refusal's findings in order: by file (the message's empty one first), line, rule.
		want []contract.SecretFinding
		// secrets are the bytes no part of the refusal may hold.
		secrets []string
	}{
		{"a false positive in a fixture", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{incidentFile: source})
		}, incidentFindings, digests},
		{"a key in a file", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/key.pem": "# fixture\n" + block + "\n"})
		}, []contract.SecretFinding{{File: "notes/key.pem", StartLine: 2, RuleID: "private-key"}}, []string{body}},
		// gitleaks git reads patches only: the message needs its own scan, its finding naming no file.
		{"a key in the message", func(_ *testing.T, _ fixture, req *harvest.Request) {
			req.Message = keyMessage
		}, []contract.SecretFinding{{File: "", StartLine: 3, RuleID: "private-key"}}, []string{body}},
		// Both scans report: a leak in the commit never hides one in the message.
		{"keys in a file and the message", func(t *testing.T, f fixture, req *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/key.pem": "# fixture\n" + block + "\n"})
			req.Message = keyMessage
		}, []contract.SecretFinding{
			{File: "", StartLine: 3, RuleID: "private-key"},
			{File: "notes/key.pem", StartLine: 2, RuleID: "private-key"},
		}, []string{body}},
		// The adapter reads the report a real gitleaks wrote (testdata, recorded as the README says).
		{"the adapter's leak code and report", func(t *testing.T, _ fixture, req *harvest.Request) {
			req.Scanner = gitleaks.New(fakeGitleaks(t, "FOUND", string(read(t, "testdata/gitleaks-git-report.json"))))
		}, incidentFindings, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			req := f.request(t)
			tc.edit(t, f, &req)
			out, err := harvest.Harvest(livewait.Context(t), req)
			r := refused(t, f, out, err, contract.FailureClassSecretInOutput, "secret")
			if !slices.Equal(r.Findings, tc.want) {
				t.Errorf("refusal findings %+v, want %+v", r.Findings, tc.want)
			}
			shown := err.Error() + "\n" + fmt.Sprintf("%+v", *r)
			for _, secret := range tc.secrets {
				if strings.Contains(shown, secret) {
					t.Errorf("the refusal repeats a secret: %s", shown)
				}
			}
		})
	}
}
