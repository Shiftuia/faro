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
| AC-7 | `TestHarvestRefusesASecretInContentOrMessage`: a key in a file, in the message, or the adapter's leak code from a stand-in gitleaks. |
| AC-8 | `TestHarvestFailsLoudlyWithoutAWorkingScanner`: no scanner, a missing executable, exit 3, gitleaks' default leak code 1, a failing port, a missing run directory. |
| AC-9 | `TestHarvestRunsNothingTheWorkspaceGitConfigNames` |

Every refusal is checked as a `*harvest.Refusal` of its class and reason with no output and no out ref. Only limits and an unchanged tree also leave the clone's object count (`count-objects -v`, loose plus packed) unchanged: any other refusal may leave unreferenced objects, which GC prunes.

## Assumed API
Package `harvest`: `Harvest(ctx, Request) (*Output, error)`; `Request{Clone, Workspace, Scratch, Base, Run, Protected, Sensitive, Limits, Author, When, Message, RequireChange, Scanner, GitTimeout}`; `Limits{MaxChangedFiles, MaxChangedBytes, MaxFileBytes}`; `Output{Commit, Tree, Ref}`, nil with a nil error for an unchanged `blocked` tree; every refusal is a `*Refusal{Class, Reason, Path}` reachable with `errors.As`. `SecretScanner.Scan(ctx, repo string, base, commit contract.GitSHA, message string) (leaked bool, err error)`, `repo` being `Request.Clone`. Package `gitleaks` under adapters: `New(binary string)` returns a `harvest.SecretScanner` and passes its own leak code after `--exit-code`. Reasons: `no_change`, `limit`, `gitlink` (class `harvest_refused`), `protected` (`permission_violation`), `secret` (`secret_in_output`). A gitlink's path may end in `/`. `Scratch`'s parent, the run directory, exists; the harvest never creates it.

dev-repo-min (`exact_test.go`) assumes `Request.ProtectedExact []contract.RelPath`, set by name so the suite compiles first: a change to such a path, compared whole (an edit, a deletion, the old side of a rename), is `permission_violation`/`protected` naming it; a namesake elsewhere is recorded.

The worker, GC, config and declaration halves are in step10 (`rw_harvest_test.go`, `rw_test.go`), daemon (`gc_outrefs_test.go`, `writable_test.go`), step5 and declaration.
