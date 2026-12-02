# 0006 Durable submit intent; only confirmed, current answers decide

## Context
A lost reply can hide a granted lease, and acting on a stored, stale or merely refused answer handed off grants or cleared intents that proved nothing.

## Decision
The adapter commits its submit intent in `broker_ref` before the first send and reconciles with capped backoff and no retry or time bound: replay in the same session, look up by request after it ends, resubmit only after a confirmed never-received. Only a decoded answer with the status the contract gives it, asked in the current history and still valid when applied, decides (INV-19, INV-20).

## Why not the alternative
A bounded give-up can orphan a real grant. Deciding from a stored view, an older history or a refusal releases or hands off capacity on evidence that does not hold.
