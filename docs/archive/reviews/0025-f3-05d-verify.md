> Historical, not authoritative. Step-5 round-2 verification by Codex gpt-6.2-sol (sasha), 28.11: 7/8 closed; remainder moved to status Next per D-122.

Round 2 of 2 reviewed `f3-step5` at `5d9dfb1`. Seven findings are closed. Finding 3 still has a realistic startup counterexample, and Git replacement refs can silently change pinned instructions.

| Finding | Status | Evidence |
|---|---|---|
| 1. Populated down migration | **Closed** | With foreign keys enabled and a `start_job` referencing its task and run, the down SQL removed all application tables. Reapplying the migration produced an empty outbox. [Migration](db/migrations/0001_init.sql:281) |
| 2. Raw timestamp access | **Closed** | The sqlc handle is private, `WithTx` is no longer promoted, and `store.New(tx)` exposes the canonicalizing wrappers. [Store API](store/queries.go:29) |
| 3. Missing effective role | **Not closed** | The original config-only rename is rejected, and startup checks populated roles on active execute runs. A queued task pinned to `research` v1 can still pass startup after v2 changes its default role. See rank 1 below. |
| 4. Delivery retry account check | **Closed** | Delivery backoff skips account checks. A non-waiting execute run without an account fails, and waiting execute retries still check inherited pins. [Startup checks](store/startup.go:184) |
| 5. Instruction symlink and YAML `null` | **Closed** | The pinned tree entry must have regular-file mode, and each instruction element must be a YAML string. [Tree check](roles/roles.go:220) · [YAML check](roles/roles.go:50) |
| 6. Shared client digest | **Closed** | Config validation rejects a second client with the same digest. [Client validation](config/validate.go:141) |
| 7. Early claim | **Closed** | After selection, the generated atomic claim affected zero rows one nanosecond early and one row at `not_before`. [Generated claim](store/internal/sqlcgen/queue.sql.go:110) |
| 8. Missing or null `repos` | **Closed** | Startup rejects `{}` and `{"repos":null}` and accepts `{"repos":[]}`. [Startup spec check](store/startup.go:107) |

1. **Major, realistic — startup misses roles required by pinned declarations.** Queue a `research` v1 task without a role override. Install v2 with default role `analyst` and remove the `dev` bridge. Config validation sees v2, and the startup scan sees a null task role and no active run. FR-12 still pins the task to v1, so claiming it creates a `dev` run that fails at admission. **Simplest fix** is to check the effective execute role from the task’s stored declaration in the existing startup transaction, honoring `role_override`. [FR-12](docs/SPEC.md:67) · [Startup scan](store/startup.go:83) · [Role resolution](core/task/apply.go:1064) · [Admission failure](core/task/apply.go:824)
2. **New, silent corruption — Git replacement refs can change instructions under the same commit SHA.** A local replacement ref for an instruction blob leaves the tree entry’s regular-file mode and the recorded commit SHA intact. Git’s `cat-file` follows the replacement and returns different bytes. **Simplest fix** is to add `--no-replace-objects` to the shared `runGit` invocation. [Blob read and Git invocation](roles/roles.go:233)

The nullable filter types and generated-package-only lint exemption are present. I prepared all 38 generated statements in in-memory SQLite and checked the filter bindings, migration, claim timing, and startup projections there. `git diff --check` passed. I left the worktree untouched and skipped `make check` and the Go suite because they write files.

**Verdict — fix step needed.**