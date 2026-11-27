# Exotic failures register (D-107)

Known rare failures that are handled generically (crash-only, rejected at the boundary, or accepted) rather than with bespoke recovery. Add a row whenever a review, plan or test names one. "Proper fix" says what it would take to handle the case specifically, if we ever want to.

| id | failure | current handling | consequence | source | proper fix |
|---|---|---|---|---|---|
| X-1 | Integers above 2^53-1 in a work-type declaration | the loader rejects them; the schema bound will be lowered (status: Next) | a declaration is refused at startup | review 0009 | exact integer serialization (but that leaves RFC 8785) |
| X-2 | Timestamps with sub-precision fractions (e.g. 1e-10 s) | rejected at the wire decoder and typed core boundary (9-digit cap, step 3i) | the input is refused | 0010 R5-9 | arbitrary-precision timestamp comparison |
| X-3 | NUL or control characters in agent-supplied text | rejected at the boundary; decision question/labels with NUL take `invalid_output` (step 3i) | the agent result takes `invalid_output` | 0010 R5-7, 0011 R5-2 | escaping/storage that accepts them |
| X-4 | Multibyte paths near the 512-character bound | lengths counted in UTF-8 characters; oversized combined `path@sha` keeps delivery success with null `delivery_ref` (step 3i) | none within 512 chars; null ref if joined path+sha exceeds 512 | 0010 R5-12, 0011 R5-8 | raise `outcome.delivery_ref` maxLength to cover `512 + 1 + 40` |
| X-5 | Malformed terminal metadata (duplicate invocation `n` or reversed transcript offsets) | settled as `failed(protocol_error)` with persistable empty invocations, nil transcript, and `CloseRun` (step 3i) | run fails with `protocol_error` and opens a failure gate unless cancel wins | 0010 R5-6 | schema-level cross-field validation in the worker before emission |
| X-6 | Duplicate JSON member names in contract schema files (including Unicode escapes) | rejected during schema ingestion in `contractgen` and `contract/decode` (step 3i) | codegen or startup fails closed | 0010 R5-13 | — |
