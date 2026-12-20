package daemon_test

import (
	"context"
	"database/sql"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Task 71060: the model price catalog is the TOML file `model_catalog_file` names, read with the config at
// `faro serve` start, on every SIGHUP reload and by `faro config validate`; a stage run's `estimate` is derived on
// each read from its stored tokens and the catalog in force. The defaults for what the brief leaves open:
//   - The seeded run's route model is the alias `opus` and its invocations report no model, so the estimate
//     prices the route model through the alias, and an empty catalog lists `opus` itself unresolved.
//   - A reload with the config file unchanged and only the catalog edited still re-reads the catalog and logs
//     config_reloaded or config_reload_failed like any other reload.
//   - Usd is compared as an exact rational: "0.024" and "2.4E-2" are the same estimate.

const (
	catalogModel  = "claude-opus-5-5"
	catalogAlias  = "opus"
	pricedRun     = "0193a1b2-0000-7000-8000-000000000e71"
	pricedCreated = "0193a1b2-0000-7000-8000-000000000e72"
	// The seeded invocations started on 2026-12-01: a row effective from 2026-11-24 is in force for them and
	// one effective from 2026-12-10 is not.
	invocationStart = "2026-12-01T10:00:00.000000000Z"
	invocationEnd   = "2026-12-01T10:05:00.000000000Z"
	listRates       = `input = "5", output = "25", cache_read = "0.5", cache_write = "6.25"`
	fixedRates      = `input = "15", output = "75", cache_read = "1.5", cache_write = "18.75"`
	laterRates      = `input = "100", output = "100", cache_read = "100", cache_write = "100"`
)

// pricedInvocations are the seeded run's stored invocations. Under listRates the first is
// (1000*5 + 200*25 + 3000*0.5 + 400*6.25) / 1e6 = 0.014 and the second 2000*5 / 1e6 = 0.01, 0.024 together;
// under fixedRates (each rate x3) they are 0.042, 0.03 and 0.072.
var pricedInvocations = []struct {
	input, output, cacheRead, cacheWrite int
	cost                                 string
}{
	{1000, 200, 3000, 400, "0.42"},
	{2000, 0, 0, 0, "0.08"},
}

const catalogModels = `[[models]]
id = "` + catalogModel + `"
provider = "anthropic"
family = "claude"
label = "Claude Opus 5.5"
aliases = ["` + catalogAlias + `"]
`

// priceRow is one [[prices]] row; rates is the body of its usd_per_mtok inline table, written raw so a test
// can put a float or a bad literal in it.
func priceRow(model, effectiveFrom, rates string) string {
	return `
[[prices]]
model = "` + model + `"
effective_from = "` + effectiveFrom + `"
source = "https://www.anthropic.com/pricing"
note = "list price, checked 2026-12-18"
usd_per_mtok = { ` + rates + ` }
`
}

// useCatalog writes the catalog file and names it in the config as model_catalog_file.
func (f *fixture) useCatalog(t *testing.T, rows ...string) {
	t.Helper()
	path := filepath.Join(f.dir, "models.toml")
	f.writeCatalog(t, rows...)
	f.cfg["model_catalog_file"] = path
	f.writeConfig(t)
}

func (f *fixture) writeCatalog(t *testing.T, rows ...string) {
	t.Helper()
	put(t, filepath.Join(f.dir, "models.toml"), []byte(catalogModels+strings.Join(rows, "")))
}

// seedPricedRun stores, before serve starts, a cancelled research task whose failed execute run was routed to
// the alias opus and recorded pricedInvocations with the CLI's own cost_usd.
func (f *fixture) seedPricedRun(t *testing.T) {
	t.Helper()
	db, cfg := f.seedDB(t)
	task := seedTask(t, db, cfg, f.pin)
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, invocationEnd, task)
	payload := contract.EventPayloadStageRunCreated{Stage: "execute", Kind: "execute", Attempt: 1}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
		VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`,
		pricedCreated, fixtureTime, task, pricedRun, appliedEvent, string(jsonBytes(t, payload)))
	execSQL(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,started_at,ended_at,
		failure_class,role,resolved_cli,resolved_model,resolved_effort,route_source,account_id)
		VALUES(?,?,'execute','execute',1,(SELECT seq FROM events WHERE id=?),'failed',?,?,?,'transient',
		'research','subscription',?,'high','routing_table','primary-account')`,
		pricedRun, task, pricedCreated, fixtureTime, invocationStart, invocationEnd, catalogAlias)
	seedPricedInvocations(t, db)
}

func seedPricedInvocations(t *testing.T, db *sql.DB) {
	t.Helper()
	hash := strings.Repeat("a", 64)
	for i, inv := range pricedInvocations {
		kind := "initial"
		if i > 0 {
			kind = "repair"
		}
		execSQL(t, db, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,input_tokens,
			output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,cost_usd,usage_partial,stdout_sha256,
			stdout_bytes,stderr_sha256,stderr_bytes,event_id) VALUES(?,?,?,?,?,1,?,?,?,?,NULL,?,0,?,0,?,0,?)`,
			pricedRun, i+1, kind, invocationStart, invocationEnd, inv.input, inv.output, inv.cacheRead, inv.cacheWrite,
			inv.cost, hash, hash, pricedCreated)
	}
}

// tryStageRun reads the seeded run over the Unix socket; a failed or malformed answer is no answer.
func tryStageRun(t *testing.T, ctx context.Context, f *fixture) (*contract.StageRunRecord, bool) {
	t.Helper()
	resp, err := request(t, ctx, unixClient(t, f.socket), http.MethodGet, "http://faro/v1/stage-runs/"+pricedRun, "", nil)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false
	}
	v, err := decode.Decode("faro/stage-run.v1", body)
	if err != nil {
		t.Errorf("GET /v1/stage-runs/%s is no faro/stage-run.v1: %v\n%s", pricedRun, err, body)
		return nil, false
	}
	run, ok := v.(*contract.StageRunRecord)
	return run, ok
}

func readStageRun(t *testing.T, f *fixture) *contract.StageRunRecord {
	t.Helper()
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, "http://faro/v1/stage-runs/"+pricedRun, "", nil)
	return decodeAs[*contract.StageRunRecord](t, "faro/stage-run.v1", response(t, resp, err, http.StatusOK))
}

func decimalRat(t *testing.T, literal string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(literal)
	if !ok {
		t.Fatalf("%q is no decimal literal", literal)
	}
	return r
}

// pricedAt reports whether e prices exactly usd.
func pricedAt(t *testing.T, e *contract.CostEstimate, usd string) bool {
	t.Helper()
	return e != nil && e.USD != nil && decimalRat(t, e.USD.String()).Cmp(decimalRat(t, usd)) == 0
}

// wantPriced fails unless e is exactly usd, not a lower bound, with nothing unpriced.
func wantPriced(t *testing.T, what string, e *contract.CostEstimate, usd string) {
	t.Helper()
	if !pricedAt(t, e, usd) || e.LowerBound || len(e.Unpriced) != 0 {
		t.Errorf("%s estimate = %s, want usd %s, lower_bound false, unpriced []", what, jsonBytes(t, e), usd)
	}
}

// wantRunPriced checks the run's estimate and each invocation's, by n in invocation order.
func wantRunPriced(t *testing.T, run *contract.StageRunRecord, total string, perInvocation ...string) {
	t.Helper()
	wantPriced(t, "stage run", run.Estimate, total)
	if len(run.InvocationEstimates) != len(perInvocation) {
		t.Fatalf("invocation_estimates = %s, want %d", jsonBytes(t, run.InvocationEstimates), len(perInvocation))
	}
	for i, usd := range perInvocation {
		got := run.InvocationEstimates[i]
		want(t, "invocation_estimates n", got.N, i+1)
		wantPriced(t, "invocation "+strconv.Itoa(i+1), &got.Estimate, usd)
	}
}

// sameDecimal is exact rational equality, null equal only to null.
func sameDecimal(t *testing.T, a, b *contract.Decimal) bool {
	t.Helper()
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return decimalRat(t, a.String()).Cmp(decimalRat(t, b.String())) == 0
}

func wantCostUnchanged(t *testing.T, before, after *contract.StageRunRecord) {
	t.Helper()
	if before.Usage == nil || after.Usage == nil || before.Usage.CostUSD == nil ||
		!sameDecimal(t, before.Usage.CostUSD, after.Usage.CostUSD) {
		t.Errorf("usage.cost_usd moved with the catalog: before %s, after %s", jsonBytes(t, before.Usage), jsonBytes(t, after.Usage))
	}
}

// AC-2: a catalog with a bad row refuses `faro serve` before any socket, naming the row by its model id and
// date, and `faro config validate` refuses the same config naming it too. A TOML float rate is a strict decode
// error, refused like the rest.
func TestServeRefusesABadCatalogRowNamingIt(t *testing.T) {
	for _, tc := range []struct {
		name, row string
		names     []string
	}{
		{"negative_rate", priceRow(catalogModel, "2026-12-05", `input = "-1", output = "25"`), []string{catalogModel, "2026-12-05"}},
		{"unknown_model", priceRow("claude-unknown-9", "2026-12-05", listRates), []string{"claude-unknown-9", "2026-12-05"}},
		{"duplicate_date", priceRow(catalogModel, "2026-11-24", fixedRates), []string{catalogModel, "2026-11-24"}},
		{"float_rate", priceRow(catalogModel, "2026-12-05", `input = 5.0, output = "25"`), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.useCatalog(t, priceRow(catalogModel, "2026-11-24", listRates), tc.row)

			got := start(t, faroBinary, f).refuse(t, exitDeadline)
			for _, name := range tc.names {
				if !strings.Contains(got, name) {
					t.Errorf("the refused start does not name the bad row's %q:\n%s", name, got)
				}
			}
			if _, err := os.Stat(f.socket); err == nil {
				t.Error("a start refused for its catalog left a socket")
			}

			_, stderr, err := f.cli(t, nil, nil, "config", "validate")
			if err == nil {
				t.Fatalf("config validate accepted a catalog with a bad row:\n%s", stderr)
			}
			for _, name := range tc.names {
				if !strings.Contains(stderr, name) {
					t.Errorf("config validate does not name the bad row's %q:\n%s", name, stderr)
				}
			}
		})
	}
}

// AC-2: a catalog edited to hold a bad row and reloaded with SIGHUP is refused whole: the daemon keeps serving
// with the old config and the old catalog, logs config_reload_failed naming the row, health reports the read
// failed with that reason, no config.applied is recorded, and the stored run reads the same estimate as before.
func TestReloadRefusesABadCatalogAndKeepsTheOldPrices(t *testing.T) {
	f := newFixture(t)
	f.useCatalog(t, priceRow(catalogModel, "2026-11-24", listRates))
	f.seedPricedRun(t)
	p, log := startLogged(t, f)
	before := readStageRun(t, f)
	wantRunPriced(t, before, "0.024", "0.014", "0.01")
	applied := latestApplied(t, f)

	f.writeCatalog(t, priceRow(catalogModel, "2026-11-24", fixedRates), priceRow(catalogModel, "2026-12-05", `input = "abc", output = "25"`))
	p.reload(t)
	line := p.awaitLog(t, log, "config_reload_failed")
	for _, name := range []string{catalogModel, "2026-12-05"} {
		if !strings.Contains(line, name) {
			t.Errorf("config_reload_failed does not name the bad row's %q: %q", name, line)
		}
	}
	var cfg contract.HealthConfig
	p.await(t, "health reporting the catalog reload failed", func(ctx context.Context) bool {
		var ok bool
		cfg, ok = healthConfig(t, ctx, f)
		return ok && cfg.LastRead.Outcome == contract.HealthConfigLastReadOutcomeFailed
	})
	if cfg.LastRead.Error == nil || !strings.Contains(*cfg.LastRead.Error, "2026-12-05") {
		t.Errorf("last_read.error = %v, want the reason naming the bad row", cfg.LastRead.Error)
	}
	want(t, "newest config.applied after a refused catalog", latestApplied(t, f).seq, applied.seq)
	if line := logLine(t, log, "config_reloaded"); line != "" {
		t.Errorf("a refused catalog was reported reloaded: %q", line)
	}

	after := readStageRun(t, f)
	wantRunPriced(t, after, "0.024", "0.014", "0.01")
	wantCostUnchanged(t, before, after)
	p.terminate(t)
}

// AC-3: estimates are derived on each read, so correcting a price row and reloading re-prices an invocation
// stored before it with no write: the same run reads the corrected rates' exact sum, a row effective after the
// invocations started does not apply to them, and the CLI-reported usage.cost_usd stays as recorded.
func TestReloadWithAFixedPriceRepricesAnOldInvocation(t *testing.T) {
	f := newFixture(t)
	f.useCatalog(t, priceRow(catalogModel, "2026-11-24", listRates))
	f.seedPricedRun(t)
	p, log := startLogged(t, f)
	before := readStageRun(t, f)
	wantRunPriced(t, before, "0.024", "0.014", "0.01")

	f.writeCatalog(t, priceRow(catalogModel, "2026-11-24", fixedRates), priceRow(catalogModel, "2026-12-10", laterRates))
	p.reload(t)
	p.awaitReloadOutcome(t, log)
	var after *contract.StageRunRecord
	p.await(t, "the stored run re-priced at the corrected rates", func(ctx context.Context) bool {
		var ok bool
		after, ok = tryStageRun(t, ctx, f)
		return ok && pricedAt(t, after.Estimate, "0.072")
	})

	wantRunPriced(t, after, "0.072", "0.042", "0.03")
	wantCostUnchanged(t, before, after)
	p.terminate(t)
}

// AC-3: a config with no model_catalog_file has the empty catalog: serve starts, and the run and each of its
// invocations read usd null, not a lower bound, with the route model listed unresolved.
func TestServeWithoutACatalogLeavesEveryModelUnresolved(t *testing.T) {
	f := newFixture(t)
	f.seedPricedRun(t)
	p, _ := startLogged(t, f)
	run := readStageRun(t, f)

	estimates := []*contract.CostEstimate{run.Estimate}
	for i := range run.InvocationEstimates {
		estimates = append(estimates, &run.InvocationEstimates[i].Estimate)
	}
	want(t, "invocation_estimates", len(run.InvocationEstimates), len(pricedInvocations))
	for _, e := range estimates {
		if e == nil || e.USD != nil || e.LowerBound || len(e.Unpriced) != 1 ||
			e.Unpriced[0] != (contract.UnpricedModel{Name: catalogAlias, Reason: contract.UnpricedModelReasonUnresolved}) {
			t.Errorf("estimate without a catalog = %s, want usd null, lower_bound false, unpriced [{%s unresolved}]",
				jsonBytes(t, e), catalogAlias)
		}
	}
	reported := contract.Decimal("0.5")
	if run.Usage == nil || !sameDecimal(t, run.Usage.CostUSD, &reported) {
		t.Errorf("usage = %s, want the CLI-reported cost_usd 0.5 kept beside the estimate", jsonBytes(t, run.Usage))
	}
	p.terminate(t)
}
