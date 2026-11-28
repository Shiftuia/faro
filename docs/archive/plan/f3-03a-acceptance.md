> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3a: acceptance tests for `0003-core-task` (test author run, tests only)

You write the **acceptance tests** for faro Ф3 step 3 (`docs/phase-3-slice.md`, row 3). A separate run on a different model implements it and **may not edit `acceptance/`**.

Work on branch **`f3-step3`** in this worktree. Commit and push the branch only.

## Read
- `docs/phase-3-slice.md` (vocabulary, rows 3–4, the ownership rule)
- `docs/adr/0001`–`0005`
- `docs/PROJECT_SPEC.md`
- `docs/acceptance-scenarios.md` (R-1, R-2, L-3, L-3b, L-6, R-9)
- `docs/open-questions.md`
- `contracts/` and the generated `contract` package
- `specs/0001-module-contracts.md`
- `acceptance/step1/` (its source rules bind core: purity, the time allowlist, no `fmt`/`encoding/json`)

For lessons on how to test a pure core with an invariant oracle, see hostres step 2: `~/dev/hostres/acceptance/step2/` (the `policy.Pass` oracle and random scenarios) and reviews `~/dev/hostres/docs/reviews/0007`.

## Step 3 delivers (your tests define "done")
- **`core/task`**:
  - task and run lifecycle as pure transitions;
  - a recorded cancel that wins at `ended` (V-11);
  - the retry ladder with `retry_after`;
  - gates from `x-faro-gate-kinds`;
  - pending intent;
  - `lease_observed` ordered by `(history_gen, rev)`;
  - `stage_run.ended` closing commands.
- **`core/graph`**.
- **The work-type loader.** It parses only from bytes, since core does no IO.

Write `README.md` with the minimal interface: package paths, the transition function signature(s), and the input and output types drawn from `contract`. Keep it pure and deterministic: no clock (time is an input), no map iteration order in outputs, no errors-as-strings with `fmt`.

## Write, in `acceptance/step3/` only
- **Table tests per transition.** Every (state, input) pair is either a defined transition or an explicit rejection. Generate the pair list from the contract enums, so a new state or input fails the test until someone classifies it.
- **Core-level scenarios:** R-1, R-2, L-3, L-3b, L-6, R-9 (settle rule). Each test cites its scenario.
- **An invariant oracle checked after every transition**, plus a random-sequence property test with a fixed seed list (no `math/rand` in core; tests may use it). Examples of invariants: terminal is absorbing, cancel wins at `ended`, rev is monotonic, at most one open run.
- **Determinism:** the same inputs give byte-equal outputs; shuffled map inputs give the same output.

## Must not
- Write implementation outside `acceptance/`.
- Use regex.
- Use real time: tests pass time values explicitly.

## Acceptance
- **AC-1:** every scenario listed has a test that cites it.
- **AC-2:** the README interface is defined.
- **AC-3:** the branch is pushed, and only `acceptance/step3/` changed.
