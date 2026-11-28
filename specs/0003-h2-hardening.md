# Ф3 H2 hardening completion

Scope follows [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md) §3–§6 (origin: ADR-0006) and [docs/SPEC.md](../docs/SPEC.md) §5.2 (`H2-AC-1`–`H2-AC-10`).

- **AC-1:** The full research result schema enforces 1–4000 Unicode characters for question text, 1–64 for option IDs, and 1–200 for option labels. Code generation checks the bounds against the shared agent constraint table. The agent-facing wire profile retains its description-based bounds.
- **AC-2:** Contract generation rejects a fixed gate option enum whose order differs from the option table in the source document.
- **AC-3:** `make check` detects tracked output changes and untracked generated files. It accepts matching generated outputs in an uncommitted worktree.
- **AC-4:** After `go clean -testcache`, `make check` passes three consecutive runs, including H2 and the earlier acceptance suites. The core unit test expects a canonical UTC deadline from a whole-second input.
