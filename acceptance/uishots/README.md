# UI screenshots for agents (task 924)

Run `go test -count=1 ./acceptance/uishots` on Linux or macOS for the fixture; `go test -count=1 -tags realproc
./acceptance/uishots` on Linux with `chromium` on `PATH` (the Go toolchain image) for the script itself.
`TestDeployerBuildsTheToolchainThatRunsFarosGate` runs the realproc test inside the built image with no network.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

| Criterion | Test | Evidence |
|---|---|---|
| AC-1 | TestUIShotsPhotographsEveryPageAtEveryViewport (`-tags realproc`), TestToolchainImageInstallsAHeadlessBrowser (deploy) | The executable ui-shots.sh under scripts, run from the root with `GOPROXY=off` after a warm-up build of `./cmd/faro`, exits 0 in under 60 s, prints only the twelve PNG paths, each `$TMPDIR/ui-shots/<page>-<W>x<H>.png` (`screen`, `task`, `work-types`; 1280x800, 1600x900, 2560x1400 and the phone's 390x844, task 69097) with exactly that IHDR size, not one flat colour, the three pages of a viewport pairwise different. `$TMPDIR` then holds only `ui-shots` and no process names it. The image's apt installs `chromium` and a `fonts-dejavu*` package. |
| 69097 AC-2, AC-3 | TestUIFitsA390x844PhoneWithoutSidewaysScroll (`-tags realproc`) | Over the seeded state at a fixed read clock, headless chromium frames the screen, the running task's page, the work types and an unknown path at 390x844: each page's scroll width is at most its viewport's, no table cell or accounts element reaches past it, every shown table cell is at least 60% of the viewport wide (a card's row), and on a shown account row or pool sub-row the state shares the name's line, each window sits on its own line below the name (task 77171) and the spend sits on the name's line to its right, overlapping nothing (task 74008). |
| 77171 AC-1 | TestUIAccountsFitA1280DesktopInAlignedColumns (`-tags realproc`) | The seeded screen framed at 1280x800 has a scroll width at most its viewport's, no accounts element past it, every shown row's status starting at one x and every row's last window ending at one x; every window and every bar of every row starts at one x and ends at one x, each window on a line of its own, and some row shows three windows (task 78203). |
| 83018 AC-1, AC-2 | TestUIBacklogAndFinishedSortFilterShowMoreAndSurviveRefresh, TestUIFinishedRefreshShowsATaskCancelledBelowTheFirstPage, TestUIBacklogAndFinishedFit1280AndPhoneWithCollapsedColumns (`-tags realproc`) | In headless chromium over seeded backlog (4 tasks) and finished (105 tasks) rows: Backlog opens with all held tasks (no show-more), sorts age asc/desc and filters client-side by title substring, repo, work type, class and exact label; Finished loads 100 tasks with scope note and `'show more'`, loads the remaining 5 via `/ui/finished?before_seq=`, updates scope note and hides `'show more'`; open state, sort, filters and loaded Finished rows survive a `/ui/live` refresh; a backlog task cancelled below the first page's cursor leaves Backlog and shows among the loaded Finished rows at the next refresh; only GET requests are sent. At 1280x800 all columns and filters fit; at 390x844 secondary columns collapse while primary cards and filters fit without sideways scroll and a sort control, hidden on a desktop, sorts Backlog by age. |
| AC-2 | TestSeedWritesEveryRowTheShotsNeed, TestSeedIsDeterministic | `uishots.Seed` leaves a config `config.Load` accepts and `server.data_dir/faro.db` holding: a running `dev.repo` task with an active run, a blocked task with one open gate, a queued task and 20 closed tasks (titles of 100+ characters, delivery refs `inbox/<60+ byte path>@<commit>`); `/ui/` at a fixed read clock shows every configured account as one row, one each working, available and limited above the `N off` disclosure and off and signed out behind it, accounts of the four CLIs (subscription, codex, agy, opencode), an agy account with its two Gemini windows in use and one switched off behind the disclosure, an open `route_incompatible` alert with its detail, a window shown as reset at 0 %, a spend, and an available account whose block ended (tasks 74008, 77171); a subscription that reported only its weekly window shown as that one `week` window, a codex account limited until a generic `limit` block with two windows shown as three bars and never the word limit, an account whose generic block passed showing neither `limit` nor `until`, and an opencode account with no window (task 78203). `/ui/` shows every fixture task, the gated task's page offers `faro gate answer`, `/ui/work-types` lists `dev.repo`. The running task holds a `failed(limit)` run with a `partial_output` whose page row shows `partial <7 hex>` (task 58970). Two seeds write the same ids, timestamps, states, titles and refs. |

AGENTS.md's UI rule (AC-2) is documentation, which no test asserts.

## Required API
Package `github.com/Shiftuia/faro/internal/uishots` (a new go-arch-lint component; `tools/` is protected):
```go
type Fixture struct {
	Config                 string          // absolute config.toml faro serve starts on (FARO_CONFIG)
	Running, Gated, Queued contract.UUID   // the running dev.repo task, the blocked gated one, the queued one
	Recent                 []contract.UUID // the 20 closed tasks Recent shows
}
func Seed(ctx context.Context, dir string) (Fixture, error) // dir exists, empty, short (socket paths)
```

## Defaults
- Every path Seed writes is under `dir`. Ids and timestamps are fixed (no clock, no random id); a config value may
  name `dir`'s paths, so event payloads are not compared.
- The script photographs `Fixture.Running`'s task page. Its own logs go to stderr; stdout is the PNG list alone.
- A screenshot is the viewport, not the full page: its PNG is exactly the viewport's size at device scale 1.
- How the browser authenticates (a loopback bearer, a proxy over the owner socket) is the implementer's choice.
