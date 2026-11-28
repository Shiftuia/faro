# Working on Faro

Read `README.md` first, then use the task map below. **Rule:** read archived historical documents only when a brief explicitly names a file there; the current documents below are self-sufficient.

| Task | Start here |
|---|---|
| Change behavior or an API | `docs/SPEC.md`, `docs/INVARIANTS.md`, then the relevant schema and examples in `contracts/` |
| Change scheduling, state, SQL, or recovery | `docs/ARCHITECTURE.md`, `docs/INVARIANTS.md`, `db/migrations/`, `db/queries/`, and the relevant spec-lite in `specs/` |
| Change a work type, runner, or delivery | `docs/SPEC.md`, `docs/ARCHITECTURE.md`, `config/work-types/`, and the worker/job/result contracts |
| Change `hostres` integration | `docs/INVARIANTS.md`, `contracts/hostres/PIN.json`, then the broker's current spec and contract |
| Review a decision or trace an old failure | `docs/decisions.md` and `docs/exotic-failures.md` first; inspect archived history only when a brief names a file there |

## Workflow and discipline
- **Spec & contracts first:** write a short spec-lite in `specs/` with numbered `AC-n` before code. Land contract (`contracts/`) and DDL (`db/migrations/`) changes before logic. Regenerate with `make contracts` when changing schemas.
- **Acceptance boundary:** keep acceptance authoring in a separate run. The implementing run must not edit `acceptance/`. Apply the spec-and-tests gate (D-096), read/apply boundary audit (D-113), simplest-fix rule and two-round cap (D-122), and stopping rules (D-112) in `docs/decisions.md`.
- **Verification:** run `make check` before committing (checks codegen parity, archive-reference and size gates, `go vet`, `golangci-lint`, `go-arch-lint`, and `CGO_ENABLED=0 go test ./...`).
- **Decisions & status:** the plan of record is `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md` (its "Журнал решений" is accepted; do not re-litigate). Raise any real conflict in the step result's `questions` with evidence and a concrete alternative. Record every new decision (`D-NNN`) in `docs/decisions.md` in the same commit, and update `docs/status.md` on every merge to `main`.
- **Read-only boundaries & git:** keep v1 (`~/dev/shuffler`), Hermes (`~/.hermes/kanban.db`), `contracts/hostres/` (vendored pin), and the host read-only (automation owns host configuration). Write repo material in English. Follow the step branch workflow, commit with clear messages, push completed changes as directed by the step, and never force-push.
