# Harvest acceptance (`simplify-harvest`)

Run `go test -count=1 ./acceptance/harvest` on Linux. Each test builds a fixture clone and a run's independent checkout with real git (no user or system config, hooks off) and scans with the host's `gitleaks`: `FARO_TEST_GITLEAKS`, else `gitleaks` on `PATH`, else `~/bin/gitleaks`. The suite never skips a scan, so it fails without one. The secret fixture is a key-shaped fake PEM block that gitleaks' `private-key` rule matches.

| Criterion | Tests |
|---|---|
| AC-1 | `TestHarvestRecordsOneCommitOnACreateOnlyOutRef`: one commit on the out ref with the fixed identity and clock, every change but the ignored file and the owner marker, no other ref and not the workspace's index touched; one scan, of that commit in Faro's clone against the base with its message, before the out ref exists; an existing out ref is never moved; a directory replaced by a file. |
| AC-2 | `TestHarvestOfAnUnchangedTree`: `no_change` on `done`, nothing written; nothing on `blocked`. |
| AC-3 | `TestHarvestLimitsStopBeforeAnyObjectIsWritten` |
| AC-4 | `TestHarvestRefusesGitlinks`: a nested repository, a tracked gitlink filled with another commit, a tracked file replaced by a nested repository. |
| AC-5 | `TestHarvestRefusesAChangedProtectedPath`: the contract's prefix and component entries, a renamed parent; a namesake of the anchored `docs/` below the root is recorded. |
| AC-6 | `TestHarvestNamesChangedSensitivePaths`: a `.github/` workflow and a nested `.envrc` are recorded and named by `Faro-Sensitive` trailers after the worker's own. |
| AC-7 | `TestHarvestRefusesASecretInContentOrMessage` (`secret_test.go`): a key in a file, in the message, in both, or the adapter's leak code and report from a stand-in gitleaks. |
| AC-8 | `TestHarvestFailsLoudlyWithoutAWorkingScanner`: no scanner, a missing executable, exit 3, gitleaks' default leak code 1, the leak code with a report naming no finding, a failing port, a missing run directory. |
| AC-9 | `TestHarvestRunsNothingTheWorkspaceGitConfigNames` |

Task 1596 (a repo that ignores `.faro-owner`), AC-1: `TestHarvestSucceedsInARepoThatIgnoresTheOwnerMarker` (the marker ignored by name, anchored, by a pattern, or in the clone's `info/exclude`), `TestHarvestOfAnUnchangedTreeInARepoThatIgnoresTheOwnerMarker` and `TestSnapshotInARepoThatIgnoresWhatItLeavesOut` (marker and excluded path both ignored); the worker half is step10's `rw_harvest_reason_test.go`.

Every refusal is checked as a `*harvest.Refusal` of its class and reason with no output and no out ref. Only limits and an unchanged tree also leave the clone's object count (`count-objects -v`, loose plus packed) unchanged: any other refusal may leave unreferenced objects, which GC prunes.

## Assumed API
Package `harvest`: `Harvest(ctx, Request) (*Output, error)`; `Request{Clone, Workspace, Scratch, Base, Run, Protected, Sensitive, Limits, Author, When, Message, RequireChange, Scanner, GitTimeout}`; `Limits{MaxChangedFiles, MaxChangedBytes, MaxFileBytes}`; `Output{Commit, Tree, Ref}`, nil with a nil error for an unchanged `blocked` tree; every refusal is a `*Refusal{Class, Reason, Path}` reachable with `errors.As`. `SecretScanner.Scan(ctx, repo string, base, commit contract.GitSHA, message string) ([]contract.SecretFinding, error)`, `repo` being `Request.Clone`, a leak being a non-empty list. Package `gitleaks` under adapters: `New(binary string)` returns a `harvest.SecretScanner`, passes its own leak code after `--exit-code`, runs `--redact` and reads its JSON report (`--report-format json`, `--report-path` a file or `-`). Reasons: `no_change`, `limit`, `gitlink` (class `harvest_refused`), `protected` (`permission_violation`), `secret` (`secret_in_output`). A gitlink's path may end in `/`. `Scratch`'s parent, the run directory, exists; the harvest never creates it.

dev-repo-min (`exact_test.go`) assumes `Request.ProtectedExact []contract.RelPath`, set by name so the suite compiles first: a change to such a path, compared whole (an edit, a deletion, the old side of a rename), is `permission_violation`/`protected` naming it; a namesake elsewhere is recorded.

The worker, GC, config and declaration halves are in step10 (`rw_harvest_test.go`, `rw_test.go`), daemon (`gc_outrefs_test.go`, `writable_test.go`), step5 and declaration.

Task 1596 assumes a harvest independent of the repo's ignore rules, and a harvest error that is no refusal ending the run `protocol_error` with one validator error `{path: "", keyword: <step>}` whose signature digests the step: `scanner` for a missing or failing scanner, else the failing git subcommand (`add`, `update-ref`, ...).

Task 6424 (secret findings, `secret_test.go`) assumes `Refusal.Findings []contract.SecretFinding{File, StartLine, RuleID}` on a `secret` refusal: every finding of both scans (the message's with an empty `File`), ordered by file, line and rule, and never the match or the secret. The leak code with a report naming no finding is an error that is no refusal. `testdata/gitleaks-git-report.json` is a real gitleaks 8.30.1 report, recorded by committing task 6340's `SOURCE.json` (as `incidentSource` builds it, other digests) at `studio/tests/fixtures/faro-v0.44.0/` in a scratch repo and running `gitleaks git --no-banner --redact --ignore-gitleaks-allow --exit-code 91 --report-format json --report-path - --log-opts=<base>..<commit> .`; the stand-in replays it for its `git` scan and reports `[]` for its `stdin` scan. Every fixture secret is built at run time, so no test source holds one for the repo's own scan to find.

declared-stage-outcomes (`tree_policy_test.go`) assumes `Request.TreePolicy contract.TreePolicy` in place of `RequireChange`, `RecordUnchanged` and `RequireUnchanged`, and `Request.DropProtected bool` with `Request.TestPaths []contract.RelPath` (the repo contract's `test_paths`, matched as `Protected` is) in place of `DropProtectedExact`: `changed` refuses an unchanged tree `no_change`, `unchanged` refuses a changed one `invalid_output`/`changed` and records nothing otherwise, `any` records only a change, `empty_commit` records an unchanged tree as an empty commit on `Base`. With `DropProtected`, a `ProtectedExact` path in `TestPaths` (every one when `TestPaths` is empty) is left out and reported in `Output.Dropped`; any other is refused `protected`.
