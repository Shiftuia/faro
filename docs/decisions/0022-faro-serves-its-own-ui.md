# 0022 Faro serves its own read-only UI; HQ embeds it

## Context
Faro must be usable where HQ does not exist, and a panel inside HQ is a second consumer of the read API outside Faro's tests.

## Decision
The UI lives in the Faro repo and ships in the binary as an adapter over the `/v1` reads; contract and UI changes land in one `make check`. HQ reverse-proxies it behind its own login. It stays read-only until per-caller write tokens exist.

## Why not the alternative
Reimplementing the UI in HQ creates a second client and a release dependency that breaks unseen on an API change.
