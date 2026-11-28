> Historical, not authoritative. Docs-cleanup verification by Codex gpt-6.2-sol, 28.11.

**The Faro docs cleanup needs a fix step before merge.** I reviewed `f3-docs` at `eb7e92b` against `0a8158f`. All 98 original FR IDs, all 23 NFR IDs, and all 43 named Ф3 acceptance cases survive. The remaining gaps affect recovery behavior, test expectations, and active review rules.

### Acceptance coverage

- The deferred Ф4 cases `D-1`, `D-2`, and `D-3` lost their IDs. Preserve the index for deploy retry, newer deploy, and serial-per-target execution. The `G-13` cross-reference and the `V-15`/`V-16` aliases for `P-1`/`P-2` also disappeared. `S-11` was a hostres provenance reference for `L-8`. [SPEC acceptance cases](docs/SPEC.md:164) · [Architecture Ф4 scope](docs/ARCHITECTURE.md:243)
- `G-2b` loses the crash variant between writing `lease.json` and committing `started`. On restart, the stop attempt must reuse the recorded lease, emit `started` once, and avoid another submit replay. `L-8` loses the failed-GET variant, where the projection stays untouched and a later long poll retrieves the view. [SPEC G-2b](docs/SPEC.md:141) · [SPEC L-8](docs/SPEC.md:164)

### Inventory §4 gaps

- **Component boundaries, row 266.** The architecture forbids adapters from importing core, engine, or one another except through `worker`, while its table permits `api` to import `engine` and `core/queue` and `dispatch` to import `notifyout` directly. The owner table also puts `hostres_*` under preparation and lists some of those same columns under pre-start observations. Spell out which component can write the intent, record the lease identity, and update the projection. [Architecture dependencies](docs/ARCHITECTURE.md:11) · [Column ownership](docs/ARCHITECTURE.md:94)
- **Gate rules, row 269.** Restore the `decision_auto_default` prerequisite for using reserved `cancel` outside the agent’s options. The shipped `research` declaration sets it to `false`. Also say that codegen **checks** fixed option order against schema order and that automatic defaults require no human-supplied fields. [INVARIANTS](docs/INVARIANTS.md:9) · [D-109](docs/decisions.md:68) · [Research declaration](config/work-types/research.json:17)
- **Lease recovery and collection, rows 280–281.** The start-path settlement omits an already-`draining` lease. Record its view and take the `lease_lost` path without spawning, retaining the session while the lease drains. The collector section also drops the rule that, once `exec.json` exists, the exit belongs to `worker exec` and `exit.json` supplies per-invocation exit evidence. Preserve that distinction while leaving the remaining precedence decisions to steps 8–9. [Reconciliation outcomes](docs/ARCHITECTURE.md:143) · [Collector](docs/ARCHITECTURE.md:169)
- **Exotic dispositions and review cap, rows 284 and 286.** D-107 names `X-12`–`X-14`, but only the register says their bespoke fixes are deferred. D-122 drops the explicit rule that design-only rounds count toward the cap and the requirement to record why an existing primitive cannot close a finding before adding a mechanism. [D-107](docs/decisions.md:76) · [Exotic register](docs/exotic-failures.md:18) · [D-122](docs/decisions.md:16)

### Active decisions and contradictions

All 123 original decision IDs are accounted for. The five wholly superseded entries agree with the inventory. Several active clauses still need correction. [Decision inventory](plan/docs-inventory.md:111) · [Decision ledger](docs/decisions.md:3)

- **D-101 drops the known-lease qualifier.** Its blanket rejection of `started` with a null lease conflicts with `G-2e` variant `e3`. The core rejects null or mismatched refs after a lease identity is known. D-108 also labels the fixed-default rule superseded too broadly. The non-shipped `agent_default: false` policy still substitutes the fixed table, as `X-13` records. [D-101](docs/decisions.md:100) · [G-2e](docs/SPEC.md:144) · [Core identity check](core/task/apply.go:544) · [D-108](docs/decisions.md:72)
- **Retry pinning overstates the implemented guarantee.** SPEC and D-110 say `requiredRetryRoute` always uses `attempt - 1`. Session resume follows `resumed_from`, and `X-12` explicitly accepts the residual risk of a corrupt pointer targeting an older attempt. Document the intended predecessor rule and the retained exception. [SPEC retry ladder](docs/SPEC.md:104) · [D-110](docs/decisions.md:64) · [Core route lookup](core/task/apply.go:463)
- **Two workflow clauses were dropped.** D-112 omits Gemini as the implementer and Codex as its fallback when Gemini is unavailable. D-097 omits that the pre-implementation gate applies to `standard` and `critical`, and that `mechanical` has no cross-family review. [D-112](docs/decisions.md:56) · [D-097](docs/decisions.md:116)
- **Two guarantees still conflict.** `G-3e` allows three tries, while FR-102 and the architecture allow three retries. State the total push-attempt limit explicitly. NFR-11 and INVARIANTS promise one outcome for every side effect, while Discord delivery is explicitly at-least-once and has no recovery probe. State that exception in the guarantee. [Vault case and requirement](docs/SPEC.md:152) · [NFR-11](docs/SPEC.md:240) · [Notification recovery](docs/ARCHITECTURE.md:200)

### Archive and size checks

The current reference docs have no archive links or required archive reading. All 77 moved Markdown bodies match their originals after the historical header. `INVARIANTS.md` is 4,050 bytes and `AGENTS.md` is 2,495 bytes, both under the 4,096-byte gate. The worktree stayed clean. I checked the docs gates directly because `make check` invokes code generation.

**Fix step needed.**