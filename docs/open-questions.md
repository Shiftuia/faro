# Open questions for Dima

Status: step 05. Only decisions that remain. Each has a default that the ADRs, contracts and DDL already apply, so another answer is a small amendment.

| # | question | default (applied) | alternative and cost |
|---|---|---|---|
| Q9 | **Scope of "no `regexp` import".** The lint can check only faro's own packages. Dependencies may import `regexp` internally: the JSON Schema validator (`santhosh-tekuri/jsonschema`, for `pattern` support), possibly the SQLite driver and `go-systemd`. | The lint covers every package of the faro module, tests included; third-party code is not checked. None of our schemas uses `pattern`, so no regex is ever evaluated. Same answer as hostres open question 2. | Also forbid dependencies that import `regexp` (`go list -deps` in CI). That rules out the common validators and probably `go-systemd`: we would write our own schema checks and D-Bus calls (several hundred lines). |
| Q10 | **A hostres lease is lost while its run is running** (faro down longer than the 300 s session TTL, or an operator revoke). | Stop the run (`lease_lost`) and resume it under a new lease, as hostres `client-integration.md` §1 says. The work since the last checkpoint is lost, but the host never runs unaccounted work. | Let the run finish and accept its result (review F-23): no lost work, but the unit runs outside any granted lease (`draining`, then unleased) until it ends. |
| Q11 | **Ф3 scope.** Two things the review placed in Ф4 are in Ф3: Discord notifications for gates and alerts (`send_notification`), and the wall budget (FR-38). | Both in Ф3. The 10 real research tasks need someone to see gates without polling, and a looping agent is caught by no other watchdog. Cost: about half a run. | Keep both in Ф4: Ф3 gates are seen only through the CLI and the HQ panel, and a runaway agent ends only by stall or by hand. |
| Q12 | **Outcome after a verified rollback.** The change is landed on main, but production runs the previous revision. | `done(rolled_back)`: the task's code landed, so children that depend on the code proceed; `outcome.deployed` is empty. | `failed(rolled_back)`: honest for deploy statistics, but children of the task are blocked by `dependency_failed`. |
| Q13 | **Quota-aware routing in Ф3.** Ф3 runs one claude account and only Opus in the table. | No usage source and no pools in Ф3. A `limit` waits until the reset time from the CLI's terminal event. Pools, readings and cooldowns arrive in Ф4 with codex. | Add pools in Ф3 (the `quota_readings` and `account_blocks` tables and the usage collector). Needed only if Ф3 should also use Fable. |
| Q14 | **Self-deploy window (Ф4, X-9).** The maintenance unit stops faro before the backup and starts the new binary after the swap, so the API is closed for that window (about a minute once the units are drained). | Stop the daemon: nothing can be acknowledged between backup and verification, so a restore never loses a write and HQ's cursor never rewinds. Clients retry with their idempotency keys. | Online quiesce: the API stays up read-only, but every write path, timer and dispatch result needs a closed mode and its own test. |

No place was found that still needs a regex. Ids are `format: uuid`, and order and fences are integers. AC ids are integers, times are `{hour, minute}`, and micro contracts are `{system, name, version}`. Hex SHAs, UTC `Z`, absolute paths and env var names are checked by decoding or byte loops.

## Decided
- **Step 02 (Randy, 26.11; Dima confirmed Q1, Q4 and the HQ panel).**
  - Q1: v1 runs no work while faro is built.
  - Q2: accounts are ordered by weekly headroom, then config order. With pools per model, this is the lowest headroom over the weekly pools that apply to the model.
  - Q3: a gate default applies by itself only if it stops or waits.
  - Q4: gate answers come from the CLI and Discord; HQ answers later.
  - Q5: Ф4 ships claude and codex; agy follows its fixtures (decision 8: native `--json-schema` if they pass, else file mode).
  - Q6: self-deploy waits for zero active runs.
  - Q7: intake is accepted and queued while paused; `reject_if_paused` is the opt-out.
  - Q8: role facts live in the `[roles.<id>]` bridge.
  - Minimal HQ tasks panel in Ф3. Stable pool ids come from the automation collector in Ф4.
- **Step 04 (brief decisions 1–8):** apply the review with its defaults for F-2, F-6, F-32, F-34 and F-24 (plan/04-fix-log.md); UUIDv7 ids with integer seq; no regex; per-model quota pools (`applies_to`); observability first-class; agent session capture hooks in Ф3; hostres alignment with no yield and no borrow.
- **hostres defaults accepted (addendum):** faro session TTL 300 s; hostres alerts reach faro through `/v1/events` from Ф3; queue order inside a class is FIFO by lease seq.
