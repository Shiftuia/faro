# 0022 Faro serves its own read-only UI; HQ embeds it

## Context
The Ф3 exit gate planned a tasks panel inside the HQ repo. Faro is meant to run on other machines later (FR-88), where HQ does not exist, and a panel in HQ is a second consumer of the read API outside Faro's tests: an API change breaks HQ unseen. Dima wants one place for his tools, not a new site per project.

## Decision
- The UI lives in the Faro repo and ships inside the binary (`go:embed`), served by `faro serve` under `/ui/`; locally `faro ui` opens it on localhost.
- It is an adapter over the `/v1` read API only; the core does not know it. Contract changes and UI changes land in one commit and one `make check`.
- HQ embeds the same UI: its backend reverse-proxies Faro under its own origin (`/faro/`) behind the HQ login. No separate domain, no second implementation.
- Read-only first. Write actions (cancel, gate answers) come only with per-caller tokens (FR-9).
- Look and motion follow HQ: its design tokens are copied into the Faro UI, not shared as a library.
- No separate UI repo while the UI serves one backend.

## Consequences
The Ф3 exit work moves from the HQ repo to Faro plus a small HQ proxy route. HQ never decodes Faro's payloads itself.

## Status
Active
