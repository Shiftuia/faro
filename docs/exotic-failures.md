# Exotic failures register (D-107)

Known rare failures that are handled generically (crash-only, rejected at the boundary, or accepted) rather than with bespoke recovery. Add a row whenever a review, plan or test names one. "Proper fix" says what it would take to handle the case specifically, if we ever want to.

| id | failure | current handling | consequence | source | proper fix |
|---|---|---|---|---|---|
| X-1 | Integers above 2^53-1 in a work-type declaration | the loader rejects them; the schema bound will be lowered (status: Next) | a declaration is refused at startup | review 0009 | exact integer serialization (but that leaves RFC 8785) |
| X-2 | Timestamps with sub-precision fractions (e.g. 1e-10 s) | to be rejected at the decoder (step 3i) | the input is refused | 0010 R5-9 | arbitrary-precision timestamp comparison |
| X-3 | NUL or control characters in agent-supplied text | to be rejected at the boundary (step 3i) | the agent result takes `invalid_output` | 0010 R5-7, 0011 R5-2 | escaping/storage that accepts them |
| X-4 | Multibyte paths near the 512-character bound | lengths counted in characters (step 3i) | none once counted correctly | 0010 R5-12, 0011 R5-8 | — |
