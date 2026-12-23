package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/internal/fakebin"
)

// TestServeProbesAgyUsageBeforeAnyLimit pins AC-1 (task 82953) on the composed daemon: faro serve runs
// `agy usage --json` under each enabled agy account's HOME on startup without waiting for any turn or limit,
// records its model groups' weekly and five-hour windows with source "probe", and renders them as bars with
// % used and reset time on /ui/.
func TestServeProbesAgyUsageBeforeAnyLimit(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.dir, "state", "agy-varya")
	logPath := configureAgyUsageProbe(t, f, home)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	client := unixClient(t, f.socket)
	gotPct := awaitAgyProbeQuota(t, p, client)

	if gotLog := strings.TrimSpace(string(readFile(t, logPath))); !strings.Contains(gotLog, home+"|usage --json") {
		t.Errorf("fake agy log = %q, want %q", gotLog, home+"|usage --json")
	}
	for key, wantPct := range map[string]float64{"gemini/weekly": 23, "gemini/5h": 10, "3p/weekly": 27, "3p/5h": 53} {
		if got := gotPct[key]; got != wantPct {
			t.Errorf("/v1/quota agy-varya %s used_pct = %v, want %v", key, got, wantPct)
		}
	}

	resp, err := request(t, t.Context(), client, http.MethodGet, "http://unix/ui/", "", nil)
	screen := string(response(t, resp, err, http.StatusOK))
	for _, wantText := range []string{"agy-varya", "3p", "gemini", "53%", "27%", "23%", "10%", "resets"} {
		if !strings.Contains(screen, wantText) {
			t.Errorf("/ui/ missing %q for pre-limit agy-varya", wantText)
		}
	}
	p.terminate(t)
}

func configureAgyUsageProbe(t *testing.T, f *fixture, home string) string {
	t.Helper()
	must(t, os.MkdirAll(home, 0o700))
	routing := f.cfg["routing"].(document)
	routing["accounts"] = append(routing["accounts"].([]any), document{
		"id": "agy-varya", "cli": "agy", "token_file": home, "max_concurrent": int64(1), "enabled": true,
	})
	fallback := routing["table"].([]any)[0].(document)
	fallback["candidates"] = append(fallback["candidates"].([]any), document{
		"cli": "agy", "model": "gemini-3.1-pro-high", "effort": "high",
	})
	f.writeConfig(t)

	const usageReply = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` +
		`{"name":"Gemini Models","buckets":[` +
		`{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.77,"reset_time":"2099-12-27T17:07:23Z"},` +
		`{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"2099-12-23T12:00:00Z"}` +
		`]},` +
		`{"name":"Claude and GPT models","buckets":[` +
		`{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.73,"reset_time":"2099-12-27T13:24:18Z"},` +
		`{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.47,"reset_time":"2099-12-23T10:30:00Z"}` +
		`]}]}}}`
	logPath := filepath.Join(f.dir, "state", "agy-probe.log")
	script := "#!/bin/sh\nset -eu\nprintf '%s|%s\\n' \"$HOME\" \"$*\" >>" + logPath + "\nprintf '%s\\n' '" + usageReply + "'\n"
	must(t, fakebin.Write(filepath.Join(f.dir, "bin", "agy"), []byte(script), 0o700))
	return logPath
}

func awaitAgyProbeQuota(t *testing.T, p *child, client *http.Client) map[string]float64 {
	t.Helper()
	var quota struct {
		Accounts []struct {
			AccountID string `json:"account_id"`
			Pools     []struct {
				Pool    string `json:"pool"`
				Windows []struct {
					Window  string   `json:"window"`
					Status  *string  `json:"status"`
					UsedPct *float64 `json:"used_pct"`
					Source  string   `json:"source"`
				} `json:"windows"`
			} `json:"pools"`
		} `json:"accounts"`
	}
	p.await(t, "agy usage probe in /v1/quota", func(ctx context.Context) bool {
		resp, err := request(t, ctx, client, http.MethodGet, "http://unix/v1/quota", "", nil)
		if err != nil {
			return false
		}
		if err := json.Unmarshal(response(t, resp, nil, http.StatusOK), &quota); err != nil {
			return false
		}
		for _, a := range quota.Accounts {
			if a.AccountID == "agy-varya" && len(a.Pools) == 2 {
				return true
			}
		}
		return false
	})
	gotPct := map[string]float64{}
	for _, a := range quota.Accounts {
		if a.AccountID != "agy-varya" {
			continue
		}
		for _, pool := range a.Pools {
			for _, w := range pool.Windows {
				if w.Source != "probe" {
					t.Errorf("agy-varya %s/%s source = %q, want probe", pool.Pool, w.Window, w.Source)
				}
				if w.UsedPct != nil {
					gotPct[pool.Pool+"/"+w.Window] = *w.UsedPct
				}
			}
		}
	}
	return gotPct
}
