# Harvest acceptance (E4, `harvest-to-out-ref`)

Run `go test -count=1 ./acceptance/harvest` on Linux. Each test builds a fixture clone and a run's independent checkout with real git (no user or system config, hooks off) and scans with the host's `gitleaks`: `FARO_TEST_GITLEAKS`, else `gitleaks` on `PATH`, else `~/bin/gitleaks`. The suite never skips a scan, so it fails without one. The secret fixture is a key-shaped fake PEM block that gitleaks' `private-key` rule matches.

| Criterion | Tests |
|---|---|
| AC-1 | `TestHarvestRecordsOneCommitOnACreateOnlyOutRef`: one commit on the out ref with the fixed identity and clock, every change but the ignored file, no other ref and not the workspace's index touched; the scan saw each file, link target, path and the message before any object; an existing out ref is never moved. |
| AC-2 | `TestHarvestOfAnUnchangedTree`: `no_change` on `done`; nothing on `blocked`. |
| AC-3 | `TestHarvestRefusesAChangedProtectedPath`: prefix, floor, nested component, renamed parent. |
| AC-4 | `TestHarvestRefusesNestedRepositoriesGitDirsEscapingLinksAndSpecialFiles` |
| AC-5 | `TestHarvestLimitsStopBeforeAnyObjectIsWritten` |
| AC-6 | `TestHarvestRefusesASecretInContentPathOrMessage` |
| AC-7 | `TestHarvestFailsLoudlyWithoutAWorkingScanner` |
| AC-8 | `TestHarvestRunsNothingTheWorkspaceGitConfigNames` |
| AC-15 | `TestHarvestRecordsOneCommitOnACreateOnlyOutRef`, `TestHarvestOfAnUnchangedTree`: the root `.faro-owner` every fixture workspace holds, as Prepare leaves it, is never scanned or recorded, so an otherwise untouched tree is unchanged. |
| AC-17 | A directory replaced by a file is recorded (`TestHarvestRecordsOneCommitOnACreateOnlyOutRef`); a protected path's parent replaced by a link to an identical copy is `permission_violation` (`TestHarvestRefusesAChangedProtectedPath`); a tracked gitlink filled with another commit is `gitlink` (`TestHarvestRefusesNestedRepositoriesGitDirsEscapingLinksAndSpecialFiles`). |
| AC-18 | `TestHarvestFailsLoudlyWithoutAWorkingScanner`: a stand-in gitleaks (`fakeGitleaks`) whose exit status and report disagree, or whose finding has no rule or names no scanned item, and a port answer naming no item or no rule: an error that is no refusal, nothing written, no panic. |
| AC-19 | `TestHarvestRefusesASecretInContentPathOrMessage`: no file under the run directory still holds the key; a key in both a path and its file never reaches the refusal. `TestHarvestFailsLoudlyWithoutAWorkingScanner`: a scratch path whose run directory is missing fails and creates nothing. |
| AC-20 | `TestHarvestRefusesAChangedProtectedPath`: a namesake of the anchored entry `docs/` below the root is ordinary work. |
| AC-25 | What staging records is what is checked: a protected path's parent replaced by a link the agent also ignores is `permission_violation` (`TestHarvestRefusesAChangedProtectedPath`); a tracked file replaced by a nested repository, ignored or not, is `gitlink` (`TestHarvestRefusesNestedRepositoriesGitDirsEscapingLinksAndSpecialFiles`). |
| AC-26 | `TestHarvestFailsLoudlyWithoutAWorkingScanner`: exit 0 with the report `null`, and a finding whose file is outside, beside or below the scan directory, or a numbered name the scan never wrote (`00`), are errors that are no refusal. |
| AC-27 | `TestHarvestRefusalNeverRepeatsAKeyInAPath`: a key in the path of an oversized file, a file under a protected directory, an escaping link or a `.GIT` entry: the refusal (its own class, or `secret_in_output`) never holds the key, nothing is written, no file under the run directory holds it. |

"Nothing written" is the clone's object count (`count-objects -v`, loose plus packed) unchanged and no out ref.

## Assumed API
Package `harvest`: `Harvest(ctx, Request) (*Output, error)`; `Request{Clone, Workspace, Scratch, Base, Run, Protected, Limits, Author, When, Message, RequireChange, Scanner, GitTimeout}`; `Limits{MaxChangedFiles, MaxChangedBytes, MaxFileBytes}`; `Output{Commit, Tree, Ref}`, nil with a nil error for an unchanged `blocked` tree; every refusal is a `*Refusal{Class, Reason, Path, Item}` reachable with `errors.As`; `SecretScanner.Scan(ctx, scratch, []Item) ([]Finding, error)`; `Item{Kind, Path, Data}` with kinds `ItemContent`, `ItemLinkTarget`, `ItemPath` (one item, `Path` empty, every changed path on its own line) and `ItemMessage` (`Path` empty); `Finding{Rule, Item}`. The new adapter package `gitleaks` under adapters: `New(binary string)` returns a `harvest.SecretScanner`. Reasons: `no_change`, `limit`, `gitlink`, `git_dir`, `link`, `mode` (class `harvest_refused`), `protected` (`permission_violation`), the gitleaks rule id (`secret_in_output`). A nested repository's path may end in `/`. `Scratch`'s parent, the run directory, exists; the harvest never creates it.

The worker, GC, config and declaration halves are in step10 (`rw_harvest_test.go`), daemon (`gc_outrefs_test.go`, `writable_test.go`), step5 and declaration.
