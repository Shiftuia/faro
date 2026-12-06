# Change: history-tolerant-reads

## Why
A list page, the queue and task show failed with 500 when a task was pinned to a declaration an older release stored with a field a later release removed, and a restart's manifest repair warned for each such run's start job: every stored document was decoded with today's strict schema.

## What Changes
- Documents Faro stored in the past are history: one decoder, `decode.DecodeHistory`, drops a member today's schema no longer declares before validating, and is used for pinned declarations, task specs and start jobs.
- Write paths (config load, intake, new commands) keep the strict decoder; a malformed stored document or one missing a needed member still fails the read.
