# 0016 The worker reaches a broker through a launcher port

## Context
The worker starts units under a broker's fence without knowing the broker, while the engine's capacity pass already requests and releases capacity. A second path to either would race the first.

## Decision
- The port gains `Launcher`: the unit's command line, environment, group and what each exit status means before the payload. The worker never requests, observes or releases capacity and never calls the hostres adapter's `Handle`, which stays as the adapter's own command loop, pinned by its step 7 suite.
- Only the engine releases. A stop records a due `stage_run.started`, waits until the run neither holds nor awaits capacity, and reports the end only with the unit inactive.
- A wrapper's refusal of a reservation still observed held waits up to 30 s for that observation: ending first would release it and could overwrite why it was lost.
- The capacity pass first runs one interval after `Engine.Run` starts, so a recovered start is claimed before anything new is learned about its run, and runs at once when a run ends.
- The service manager, the CLI processes, repo checkouts and instruction text are worker ports; fakes stand in for them until their real implementations.

## Consequences
While the broker cannot answer, a cancelled run stays `stopping` although its unit is gone. A running unit's capacity is released when its stop is claimed, before it is inactive. `Handle` is product dead code that a later change may remove with its tests.

## Status
Active
