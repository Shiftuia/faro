# 0003 Contracts and DDL hold only the current phase

## Context
Early design kept a 1098-line vocabulary overlay for later phases and three future migrations, so every Ф3 fix was repeated across four phases with no added safety. Cutting to the Ф3 exit gate on 2026-11-26 reduced design text from 13,216 to 6,338 lines, contract files from 33 to 15, DDL lines from 1,301 to 284, tables from 16 to 10 and event kinds from 42 to 19.

## Decision
Contracts, declarations, queries and DDL describe only the current phase. There is no `next/` directory of schemas, queries or work types and no second migration before its phase starts. A later phase designs its schemas, enum values and one migration when it starts; until then its requirements are reserved ids and prose in the spec.

## Consequences
A test refuses future-phase machinery. Adding an enum value later is a deliberate breaking change landed with its migration and every switch.

## Status
Active
