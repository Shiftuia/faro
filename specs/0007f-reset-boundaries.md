# Spec 0007f acceptance criteria

Source [Step 7f brief](../plan/f3-07f-fix.md). These criteria extend [Spec 0007e](0007e-history-reset.md).

- **AC-1** Before the first deployment in Ф5, startup requires a database created with the embedded schema. Save a schema fingerprint at creation and check it on startup. A missing or different fingerprint refuses startup before recovery writes. Migration `0001` may change until Ф5. After the first deployment, every schema change gets a new numbered migration.
- **AC-2** A reset cancels request admission for the abandoned history by the time the reset commits. A command paused at transport admission with the old credentials cannot send after the commit.
- **AC-3** On a lower lease revision, compare the responding instance with the instance associated with the stored projection. An SSE cursor that already moved to the restored instance, followed by a Faro restart, still leaves the older projection subject to the history-loss path.
- **AC-4** A reset signal that reaches the writer after its generation was abandoned cannot reset again or touch newer intents. An abandoned lease view or SSE event reaching the writer cannot update the projection or cursor, append an observation or import, or enqueue a stop or notification.
- **AC-5** A decoded lease reply for a recorded lease with a different session or request ID triggers the history-loss path for all affected runs.
