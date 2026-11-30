# Broker boundary step

The suite spans `acceptance/boundary` (vocabulary), `tools/archcheck` (package graph) and boundary tests beside the earlier steps (the fake broker lifecycle in `acceptance/step6`). The assumed public API is listed in `acceptance/boundary/README.md`.

| Case | Acceptance criterion |
|---|---|
| AC-1 | The architecture matrix checks the real package graph; an intentionally invalid fixture module produces the expected violations. |
| AC-2 | Vocabulary checks cover Faro Go source, SQL, schemas and decoded alert and event kinds. |
| AC-3 | The step 6 lifecycle runs with an independent fake broker and with `none`; the fake drives ambiguous reply replay, cancel while waiting and capacity loss. |
| AC-4 | Real decision and failure gates enforce their configured actors. |
| AC-5 | Escalation rolls back both writes at either fault point, creates one child on replay and exposes the links through task detail. |

`go test -short ./acceptance/... ./tools/archcheck` runs them. A new adapter needs a reserved-import rule in `tools/archcheck` and its words in the vocabulary test.
