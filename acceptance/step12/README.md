# Acceptance tests: Ф3 step 12 (`0012-read-api-cli`)

The six remaining read endpoints, the matched broker wait, exact Go decimal sums, scenario R-1 through the read API, and the read CLI.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step12/
```
No network and no regex. Databases live in `t.TempDir()`; handlers are served on a query-only pool, so a read that writes fails.

## Criteria
AC-1 to AC-11 and their pinned rules are in `.agents/skills/acceptance-tests/references/step12.md`.

## Required API (the tests compile against exactly these)
Package `api`, new beside `NewReadHandler(db, cfg)` (which stays and serves all 9 routes with default deps):
```go
type BrokerSample struct { Run contract.UUID; Ref contract.BrokerRef; Wait map[string]any }
type HostFacts struct {
	Revision    contract.GitSHA
	Broker      contract.HealthBroker
	Runners     []contract.HealthRunnersElem
	Disk        contract.HealthDisk
	EngineLagMs int
}
type ReadDeps struct {
	Now          func() time.Time                                          // read clock; nil means time.Now
	Host         func(context.Context) (HostFacts, error)                 // /v1/health facts only the daemon knows
	BrokerSample func(context.Context, contract.UUID) (BrokerSample, bool) // live adapter wait sample of a run; nil means none
}
func NewReadHandlerWith(db *sql.DB, cfg contract.Config, deps ReadDeps) http.Handler
```
Package `cli`, new, at the repository root: it imports `contract`, `contract/decode` and the standard library only, so `go-arch-lint` needs a component entry for it and `cmd/faro` may call it (the CLI must not import `engine`, `store` or `api`; it speaks HTTP).
```go
type Env struct { Stdout, Stderr io.Writer; Base, Token string; Transport http.RoundTripper }
func Run(ctx context.Context, args []string, env Env) (status int)
```
`cmd/faro` wiring (`main` dispatching read subcommands to `cli.Run` with `FARO_URL` and `FARO_TOKEN`) is the implementer's, untested here.

## Choices and defaults
- The CLI is a package `cli`, not a `cmd/faro` subpackage: `main` packages cannot be imported by tests, and a leaf package keeps the engine out of the client.
- Command names pinned: `task list [--state S] [--limit N] [--before-seq N]`, `task show ID`, `stage-run show ID`, `queue`, `events [--since N] [--task ID] [--limit N]`, `insights cost|time|failure_rate --from T --to T`, `health`. Output is the server's JSON document unchanged. Exit 0 ok, 1 server or transport failure (code on stderr), 2 usage error (nothing sent).
- Host facts, broker samples and the clock reach the handler through `ReadDeps`; how the daemon fills them is not pinned. Health status: any open alert is yellow, an incompatible or unreachable broker is red.
- Percentiles are nearest rank. An insight sum that is one huge exponent literal may be served as that literal or refused with `internal`; a sum that cannot be written in 32 characters is refused.
- Query errors are `422 schema_invalid`; unknown ids `404` (`unknown_task` for tasks, `not_found` otherwise).

## Read-only UI and queue accounts
`ui_test.go` and `accounts_test.go` compile against package `ui`: `func New(reads http.Handler) http.Handler`, serving `/ui/`, `/ui/tasks/{id}` and `/ui/static/faro.css` over the read handler. They read the markup through block ids, chip classes and fixed texts listed in the change's Coder brief, never exact bytes or CSS. An unknown wait kind is a decode refusal of the whole queue read (INV-3), so the test expects that error in the queue's blocks, not the raw kind. Every task link's text is the task's title; a wait line is the first wait, with every wait in its `title`. A queue whose account usage sums to a cost no 32-character literal can write is refused with `internal` (X-18), like any other such sum.

## Compact screen and quiet capacity pass
`ui_compact_test.go`: health is one header line inside `<section id="health">` (no table, rows, `<br>` or list; a status dot `class="dot dot-<status>"`, short revision, broker, `lag` and `7ms`, `slots` with the count; "paused" only while paused; an open alert as kind and subject, no separator after the last); the page's "as of" reads "just now" for a health check 2 s before the queue's `computed_at` or any time after it (the health read comes second, so a later check is the read gap, up to an hour in the test); money is `$` with two decimals, a zero sum `$0.00`. Account windows still read "not reported yet" (`TestUIAccountWindows`).
`capacity_quiet_test.go` drives `engine.Run` with a fake clock and captures `slog.Default()`: a request the broker answers with `broker.ErrUnavailable` (the hostres adapter's "is unresolved" message) logs nothing at INFO or above through its first minute and one WARN naming the run by 15 minutes, never a second; the threshold's value and config key are not pinned. A pass failing with any other error still warns. Real time only waits for passes.

## Pipeline in reads (`ui-pipeline-reads`)
`pipeline_reads_test.go` and `list_queries_test.go` compile against `graph.Order(decl contract.WorkType) []contract.Key` in `core/graph` and the regenerated `api-read.v1` types; everything else goes through the read handler. Their fixture pins research and a dev.repo-lite whose stages and edges are listed in reverse, registers every shipped result schema and the `checked` outcome, and writes domain rows directly. `TestListReadQueryCountIsConstant` logs the statements the read pool's connections run, wrapping the SQLite driver; it compares 11 tasks on the two shipped pins with 51, the 40 added each pinning its own revision (same stages and edges, another version), one active run in both, and refuses any `/v1/tasks` statement naming `result_schemas`. `TestTaskPageNeverReadsBeyondItsLimit` reads `/v1/tasks?limit=1` with an older task past the limit holding an unwritable usage sum, or pinning a declaration whose `schema` is the retired `faro.work-type.v1`. `TestHugeExponentCost` now expects the task list refused when a listed task's usage sum cannot be written, like the queue.
