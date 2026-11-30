# Acceptance tests: Ф3 step 2 part 1 (`0002-spikes`)

Pin `AC-1`–`AC-7` of `specs/0002-spikes.md` against `testdata/claude/`, `docs/status.md` and `docs/decisions.md`. Standard library only; no network. The implementing run must not edit this directory.

```
CGO_ENABLED=0 go test ./acceptance/step2/
```

`TestAC1`–`TestAC6` test the fixtures and `MANIFEST.md`. `TestAC7` tests the docs (status row for step 2 is "in progress" and names the open parts rate-limit and sandbox; D-038 status no longer reads "active, pending step 2.").
