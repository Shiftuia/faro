# Acceptance tests: Ф3 step 7 (`0007-leases`)

The leases component: sessions, submit reconciliation, the watcher, history resets and the event subscriber.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step7/
```
Databases and repositories use temporary directories. The tests run without network access.

On Linux, `TestSlotsDaemon` builds Faro's pinned hostres module offline using its cached source and dependencies. It starts a slots daemon with temporary XDG directories and Unix sockets. It runs in the default Linux suite as a private process.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step7.md`; the shared harness rules are in that skill.
