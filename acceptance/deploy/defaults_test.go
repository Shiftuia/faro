package deploy_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// A config holding only host facts loads to exactly what the deployer's former full rendering loaded to: every
// tunable takes its documented default and every omitted path lies under server.state_dir.
func TestMinimalConfigLoadsTheDocumentedDefaults(t *testing.T) {
	f := newFixture(t)
	minimal := f.load(t, f.cfg)
	full := f.load(t, f.decode(t, "testdata/full.toml", f.pin()))
	sameConfig(t, minimal, full)
}

// An explicit value wins over its default, inside a table the config otherwise omits too, and the fields beside it
// keep theirs.
func TestExplicitValuesOverrideDefaults(t *testing.T) {
	f := newFixture(t)
	full := f.decode(t, "testdata/full.toml", f.pin())
	dataDir := filepath.Join(f.root, "data")
	opus := []any{document{"work_type": "*", "stage": "*", "tier": "*",
		"candidates": []any{document{"cli": "subscription", "model": "opus", "effort": "high"}}}}
	for _, cfg := range []document{f.cfg, full} {
		table(cfg, "limits")["agent_slots"] = int64(3)
		table(table(cfg, "limits"), "wall_budget_s")["S"] = int64(600)
		table(cfg, "timeouts")["git_s"] = int64(60)
		table(cfg, "server")["data_dir"] = dataDir
		table(cfg, "observability")["log_level"] = "debug"
		table(cfg, "routing")["table"] = opus
	}
	got := f.load(t, f.cfg)
	sameConfig(t, got, f.load(t, full))
	for _, c := range []struct {
		field     string
		got, want any
	}{
		{"limits.agent_slots", got.Limits.AgentSlots, 3},
		{"limits.wall_budget_s.S", got.Limits.WallBudgetS.S, 600},
		{"limits.wall_budget_s.M", got.Limits.WallBudgetS.M, 7200},
		{"limits.aging_s", got.Limits.AgingS, 3600},
		{"timeouts.git_s", got.Timeouts.GitS, 60},
		{"timeouts.git_fetch_s", got.Timeouts.GitFetchS, 30},
		{"server.data_dir", string(got.Server.DataDir), dataDir},
		{"server.run_root", string(got.Server.RunRoot), filepath.Join(f.state, "run")},
		{"observability.log_level", string(got.Observability.LogLevel), "debug"},
		{"observability.disk_min_free_mib", got.Observability.DiskMinFreeMiB, 1024},
		{"routing.table model", string(got.Routing.Table[0].Candidates[0].Model), "opus"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.field, c.got, c.want)
		}
	}
}

// A deployer renders host facts only and restarts: serve takes its lock, socket, database and run roots at their
// defaults under server.state_dir, and the client reaches it through the same defaults.
func TestServeRunsOnAMinimalConfig(t *testing.T) {
	f := newFixture(t)
	f.cfg["broker"] = "none"
	delete(f.cfg, "hostres")
	f.write(t, f.cfg)
	f.serve(t)
	if stdout, stderr, code := f.run(t, "health"); code != 0 {
		t.Fatalf("faro health over the default socket: exit %d\n%s%s", code, stdout, stderr)
	}
	for _, path := range []string{"faro.lock", "data/faro.db", "run", "workspace", "tmp"} {
		if _, err := os.Stat(filepath.Join(f.state, path)); err != nil {
			t.Errorf("serve on a minimal config: %v", err)
		}
	}
}

// config.applied records the validated config as JSON and every reader decodes it through config.v1, so a config
// that loads reads back as itself: each scalar key the owner sets to zero, false or "", where the config still
// loads, survives the round trip instead of turning into its default.
func TestEveryValidConfigReadsBackAsRecorded(t *testing.T) {
	f := newFixture(t)
	base := f.load(t, f.decode(t, "testdata/full.toml", f.pin()))
	sameConfig(t, readBack(t, base), base)
	var admitted []string
	for _, key := range scalarKeys(reflect.ValueOf(base), nil) {
		variant := f.decode(t, "testdata/full.toml", f.pin())
		parent := variant
		for _, name := range key.path[:len(key.path)-1] {
			parent = table(parent, name)
		}
		parent[key.path[len(key.path)-1]] = key.zero
		f.write(t, variant)
		loaded, err := config.Load(f.path)
		if err != nil {
			continue
		}
		name := strings.Join(key.path, ".")
		admitted = append(admitted, name)
		if got := readBack(t, loaded); !reflect.DeepEqual(got, loaded) {
			t.Errorf("%s = %#v loads, but its record reads back otherwise", name, key.zero)
		}
	}
	for _, name := range []string{"retry.resume_attempts", "notify.per_kind_min_interval_s", "timeouts.sqlite_busy_ms"} {
		if !slices.Contains(admitted, name) {
			t.Errorf("the config refused %s = 0; admitted only %q", name, admitted)
		}
	}
}

// An owner who turns notifications off, with no discord or target and only an explicit
// per_kind_min_interval_s = 0, finds that same table on the round trip: config.applied does not drop it for
// looking unset, and a reader does not restore its default spacing.
func TestNotifyOffReadsBackAsRecorded(t *testing.T) {
	f := newFixture(t)
	cfg := f.decode(t, "testdata/full.toml", f.pin())
	cfg["notify"] = document{"per_kind_min_interval_s": int64(0)}
	loaded := f.load(t, cfg)
	if loaded.Notify.Discord != nil || loaded.Notify.Target != nil || loaded.Notify.PerKindMinIntervalS != 0 {
		t.Fatalf("notify = %#v, want discord and target unset and interval 0", loaded.Notify)
	}
	sameConfig(t, readBack(t, loaded), loaded)
}

// readBack is cfg as config.applied records it and a reader decodes it through config.v1.
func readBack(t *testing.T, cfg contract.Config) contract.Config {
	t.Helper()
	raw, err := json.Marshal(cfg)
	must(t, err)
	v, err := decode.Decode("faro/config.v1", raw)
	if err != nil {
		t.Fatalf("the recorded config does not decode: %v", err)
	}
	if p, ok := v.(*contract.Config); ok {
		return *p
	}
	return v.(contract.Config)
}

// scalarKey is the TOML key path of a bool, number or string setting, with that type's zero.
type scalarKey struct {
	path []string
	zero any
}

// scalarKeys are v's scalar settings, reached through tables (struct fields, by their json names) and non-nil
// pointers.
func scalarKeys(v reflect.Value, path []string) []scalarKey {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return scalarKeys(v.Elem(), path)
	}
	if v.Kind() == reflect.Struct {
		var out []scalarKey
		for i := range v.NumField() {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			if name != "" && name != "-" {
				out = append(out, scalarKeys(v.Field(i), append(slices.Clip(path), name))...)
			}
		}
		return out
	}
	zero, scalar := map[reflect.Kind]any{
		reflect.Bool: false, reflect.Int: int64(0), reflect.Int64: int64(0), reflect.Float64: 0.0, reflect.String: "",
	}[v.Kind()]
	if !scalar {
		return nil
	}
	return []scalarKey{{path, zero}}
}

// An owner who sets a tunable to zero, here no resume attempt and no notify spacing, finds zero in the
// config.applied serve records, as the CLI reads it back.
func TestServeRecordsAnExplicitZero(t *testing.T) {
	f := newFixture(t)
	f.cfg["broker"] = "none"
	delete(f.cfg, "hostres")
	table(f.cfg, "retry")["resume_attempts"] = int64(0)
	table(f.cfg, "notify")["per_kind_min_interval_s"] = int64(0)
	f.write(t, f.cfg)
	f.serve(t)
	stdout, stderr, code := f.run(t, "events")
	if code != 0 {
		t.Fatalf("faro events: exit %d\n%s", code, stderr)
	}
	var page struct {
		Items []struct {
			Kind    string `json:"kind"`
			Payload struct {
				Config map[string]any `json:"config"`
			} `json:"payload"`
		} `json:"items"`
	}
	must(t, json.Unmarshal([]byte(stdout), &page))
	recorded := 0
	for _, e := range page.Items {
		if e.Kind != "config.applied" {
			continue
		}
		recorded++
		for _, c := range []struct{ table, key string }{{"retry", "resume_attempts"}, {"notify", "per_kind_min_interval_s"}} {
			section, _ := e.Payload.Config[c.table].(map[string]any)
			if v, ok := section[c.key]; !ok || v != float64(0) {
				t.Errorf("config.applied records %s.%s as %v (present %v), want 0", c.table, c.key, v, ok)
			}
		}
	}
	if recorded != 1 {
		t.Fatalf("faro events shows %d config.applied events, want 1:\n%s", recorded, stdout)
	}
}

// serve starts faro serve on this host's config and returns once its socket is at the default path; the test's
// cleanup stops it.
func (f *fixture) serve(t *testing.T) {
	t.Helper()
	serve := f.command(t.Context(), "serve")
	var log bytes.Buffer
	serve.Stdout, serve.Stderr = &log, &log
	must(t, serve.Start())
	done := make(chan struct{})
	var ended error
	go func() {
		ended = serve.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = serve.Process.Signal(syscall.SIGTERM)
		<-done
	})
	socket := filepath.Join(f.state, "faro.sock")
	livewait.Until(t, "the socket at its default path", func() bool {
		select {
		case <-done:
			t.Fatalf("serve ended: %v\n%s", ended, log.String())
		default:
		}
		_, err := os.Stat(socket)
		return err == nil
	})
}

func sameConfig(t *testing.T, got, want contract.Config) {
	t.Helper()
	if reflect.DeepEqual(got, want) {
		return
	}
	g, err := json.MarshalIndent(got, "", " ")
	must(t, err)
	w, err := json.MarshalIndent(want, "", " ")
	must(t, err)
	t.Fatalf("configs differ\ngot:  %s\nwant: %s", g, w)
}
