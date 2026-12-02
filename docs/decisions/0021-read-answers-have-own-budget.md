# 0021 A `/v1` read answer has its own size budget

## Context
A message is at most 1 MiB (INV-4), but a read answer aggregates many bounded records and can pass 1 MiB.

## Decision
Only `decode.DecodeReadAnswer` takes the larger read-answer budget, and only for the read-answer schemas. Every other entry point keeps 1 MiB and can only lower it.

## Why not the alternative
Raising the global decode limit weakens intake and every other inbound boundary for the sake of one reader.
