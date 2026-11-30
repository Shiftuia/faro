# 0016 The worker reaches a broker through a launcher port

## Context
The worker starts units under a broker's fence without knowing the broker, while the engine's capacity pass already requests and releases capacity. A second path to either would race the first. A broker's fence says nothing of a cancel until its capacity is given back, and a submitted unit can arrive late.

## Decision
- The port gains `Launcher`: the unit's command line, environment, group and what each exit status means before the payload. The worker never requests, observes or releases capacity and never calls the hostres adapter's `Handle`, which stays as the adapter's own command loop, pinned by its step 7 suite.
- Only the engine releases. For a stopped run it does so once the stop is claimed and `stage_run.started` is committed, or the worker has said that nothing is prepared (kept in memory; a requeued stop says it again). The end follows once the run neither holds nor awaits capacity and the unit is inactive.
- Before it stops a unit, or reads what a finished one left, the worker closes the run directory (`closed.json`); the payload refuses a closed one. A late unit therefore starts no CLI once its stop is dispatched or its run concluded.
- A wrapper's refusal of a reservation still observed held waits up to 30 s for that observation: ending first would release it and could overwrite why it was lost.
- The capacity pass first runs one interval after `Engine.Run` starts, and at once when capacity may be given back. The interval gives dispatch of a recovered start a head start without guaranteeing that it is claimed first.
- The service manager, the CLI processes, repo checkouts and instruction text are worker ports; fakes stand in for them until their real implementations.

## Consequences
While the broker cannot answer, a cancelled run stays `stopping` although its unit is gone. A running unit's capacity is released before it is inactive. A unit submitted before a cancel can still enter until the stop is dispatched (X-34). `Handle` is product dead code that a later change may remove with its tests.

## Status
Superseded by 0017
