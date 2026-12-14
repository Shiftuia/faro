# Acceptance tests: Ф3 step 12 (`0012-read-api-cli`)

The six remaining read endpoints, the matched broker wait, exact Go decimal sums, scenario R-1 through the read API, and the read CLI.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
`go test ./acceptance/step12/`. No network and no regex. Databases live in `t.TempDir()`; handlers are served on a query-only pool, so a read that writes fails.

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
- Command names pinned: `task list [--state S] [--limit N] [--before-seq N]`, `task show ID`, `stage-run show ID`, `queue`, `events [--since N] [--task ID] [--limit N]`, `insights cost|time|failure_rate --from T --to T`, `health`. Output is the server's JSON document unchanged (`task list` with `--json`; its default is one line per task, see `acceptance/backlog`). Exit 0 ok, 1 server or transport failure (code on stderr), 2 usage error (nothing sent).
- Host facts, broker samples and the clock reach the handler through `ReadDeps`; how the daemon fills them is not pinned. Health status: any open alert is yellow, an incompatible or unreachable broker is red.
- Percentiles are nearest rank. An insight sum that is one huge exponent literal may be served as that literal or refused with `internal`; a sum that cannot be written in 32 characters is refused.
- Query errors are `422 schema_invalid`; unknown ids `404` (`unknown_task` for tasks, `not_found` otherwise).

## Read-only UI, owner screen and live region (`ui-screen`)
`ui_test.go`, `ui_compact_test.go`, `ui_screen_test.go`, `ui_live_test.go` and `accounts_test.go` compile against package `ui`: `func New(reads http.Handler) http.Handler` over the read handler. They read markup through element ids, class tokens, `data-*` attributes, visible text and `title` values listed in the change's Coder brief (`ui_markup_test.go` is a small tag scanner), never exact bytes or CSS. Every HTML answer must carry exactly the CSP, `nosniff` and `no-store`, and hold no form, button, inline script, `on*` or `style` attribute, and no script but `static/faro.js`.
- Now, Queue and Recent are tables; Now (`ui_now_test.go`) is running and blocked tasks, one `tr` each (`gated` when the owner is asked) in `table#now-table` keyed `seq task type phase pipeline model account cost` (cost `num`), the same cells in every row, no spans, circles only in `pipeline` and first in it, `—` for no model, account or cost, the full title in a `title` in the task cell, and an ellipsis rule in `faro.css` (the one CSS read); a task the reads report twice stays in its first block (`TestUITaskShownInOneBlockOnly` widens the closed-task reads to every task). The read count compares 0 with 40 tasks (`population`). Task numbers and title width (task 24645): `ui_seq_test.go`. Every table listing tasks (Now, Queue, Backlog, Recent) starts with a `seq` column headed `#`, sorting as `num` by the bare seq, its cell `#<seq>` linking the task page as the title does, at least 54.8 px (five digits) wide. At the 1600 px HQ-iframe viewport each title column is 45% to 75% of its width before the change (`fixedBeforePx`; Backlog had no widths, so Queue's stand in), and no table's column widths exceed it there or in HQ at 1280 px. Backlog joins the fixed layout: one-line ellipsis, full title in the cell's `title`. `TestUITaskTitlesAreLinkText` accepts the `#<seq>` link beside the title link. Screenshots (AC-3) are review evidence from `scripts/ui-shots.sh`; no test reads them.
- Circle states are the `node-<state>` class tokens, in pipeline order. Counts use `count-*` ids. A null cost reads "—"; a known zero `$0.00`.
- A fragment equals its page's `<main id="live">` byte for byte at one clock. `faro.js` behaviour is host-verified; the tests ban only reaching another window, origin, method or storage, and expect it to name the ids and attributes the pages carry for it. Agent runs are execute runs that are not waiting, as the scheduler counts them; `ui/ui_test.go` is `package ui` (go-arch-lint refuses `ui` importing itself) and pins one money producer taking a nullable decimal.
- An unknown wait kind is a decode refusal of the whole queue read (INV-3), shown in the blocks the queue feeds. "as of" reads "just now" for a health check 2 s before the queue's `computed_at` or any time after it.

`capacity_quiet_test.go` drives `engine.Run` with a fake clock and captures `slog.Default()`: a request the broker answers with `broker.ErrUnavailable` logs nothing at INFO or above through its first minute and one WARN naming the run by 15 minutes, never a second; the pending run's Now lane names the broker. A pass failing with any other error still warns. Real time only waits for passes.

## Pipeline in reads (`ui-pipeline-reads`)
`pipeline_reads_test.go` and `list_queries_test.go` compile against `graph.Order(decl contract.WorkType) []contract.Key` in `core/graph` and the regenerated `api-read.v1` types; everything else goes through the read handler. Their fixture pins research and a dev.repo-lite whose stages and edges are listed in reverse, registers every shipped result schema and the `checked` outcome, and writes domain rows directly. `TestListReadQueryCountIsConstant` logs the statements the read pool's connections run, wrapping the SQLite driver; it compares 11 tasks on the two shipped pins with 51, the 40 added each pinning its own revision (same stages and edges, another version), one active run in both, and refuses any `/v1/tasks` statement naming `result_schemas`. `TestTaskPageNeverReadsBeyondItsLimit` reads `/v1/tasks?limit=1` with an older task past the limit holding an unwritable usage sum, or pinning a declaration whose `schema` is the retired `faro.work-type.v1`. `TestHugeExponentCost` now expects the task list refused when a listed task's usage sum cannot be written, like the queue.
## Task page (UI S4)
`ui_task_test.go` and the AC-4 test in `ui_live_test.go` pin the redesigned `/ui/tasks/{id}` and the main screen's sort values. `task_detail` gains a required `computed_at` (the read clock; relative times and a live run's time read against it), and a timeline row's `running_s` is the run's real time as its schema description states, live and invocation-less runs included; a summary's `running_s` stays equal to its detail's total.
- Live-region ids: `task` (header), `pipeline` and `legend` (the screen's `node node-<state>` circles; a stage run more than once reads `<stage> ×<n>`), `gate` (the open gate only; one `.option` per option, the default one alone also `.recommended` and saying "recommended", each holding one `<code>` with exactly `faro gate answer <gate_id> <option>`), `log` (one `<pre>`, the newest failed check's `log_tail` from its run's result, at most its last 60 lines) and `history` holding `table#history-table` with keys `stage attempt verdict started duration cost`.
- A run's verdict is one `.verdict` element whose first word is the succeeded run's routing key (a check's `passed` also `.verdict-green`, `failed` also `.verdict-red`), `retried` or `failed` for a failed run (its class shown in the row), `cancelled`, `running` or `waiting`. Durations read `45s`, `2m 41s`; a time reads the local `15:04`, with the day when it is not on `computed_at`'s local day, its full read timestamp as the `title`. Sort values: a num cell's `data-v` is a plain decimal (`0.666667`, never `2/3`); a cell showing "—" has an empty `data-v`. `faro.js` must sort an empty `data-v` last both ways without falling back to the dash text (K-211); that script behaviour is host-verified.

**Work types (task 595).** `work_types_test.go`, `ui_work_types_test.go` and `cli_work_types_test.go` pin `GET /v1/work-types` (`api-read.v1`'s `work_type_list`, written by the tests run with its `api.v1.yaml` path; the decoder entry and `make contracts` are the implementer's), `/ui/work-types` and `faro work-type list`, over the three shipped declarations (dev.repo-lite listed in reverse) plus `copy-NN` copies of dev.repo-lite, under a routing table and `[roles]` that tell the model rules apart. Listed are the latest `config.applied`'s declarations by name; `tasks` counts the tasks pinning that sha (open: queued, running, blocked). A stage's model is the role's `default_model`, else the most specific tier-`*` row's first candidate, else null. The page: `table#work-types-table` in a `.scroll` box under a device-width viewport, columns `name pipeline version status open total` (name's `data-v` the name), the pipeline cell the screen's `node node-pending` circles with `lbl` labels plus one `.loop` per bounded edge reading `↺ from→to ×n`, one `<details>` per row with a `.stage-detail` per stage outside its `<summary>`; the screen links to it and the task page's `#task` links it by the work type's name. The CLI line is `<name> v<n> <status>: a → b … ↺ from→to ×n`, byte for byte.
## Old declarations in reads (K-207)
`history_reads_test.go` pins research as earlier releases stored it (`intake` dropped, an intake without `repos`, removed members, and `acceptance/step12/testdata/research.v4.json`: research v4 under `faro.work-type.v1`, whose stored rows fail today's schema at `/intake` as on the host) and broken declarations (a stage without `kind` or with an unknown one, `stages` not a list). `api-read.v1` (regenerated) gives `task_summary` and `task_detail` a required nullable `pipeline_unavailable: {reason}`: null with the whole pipeline for every old pin, in the list, the queue, the detail and the screen; for a broken pin a reason naming the member or its location and an empty pipeline, while every other row reads whole. The queue may leave a broken queued task out; if it lists it, it is marked. The screen's Recent row and the task page's `#pipeline` say `pipeline unavailable`, a title holds the reason, no circle is drawn. Repeated reads through one read handler log one WARN-or-above record naming each broken sha256 (versions 777 and 778 are that test's own). `worktype.Load` and intake stay strict. `engine/history_test.go` pins the same at the engine. Since dev.repo v9 (task 8794) `workTypesFixture` renders `dev.repo` v8 as released (`shipped.AllWorkTypesReleased`).
