# Step 10b production composition

The [Step 10b acceptance README](../../../../acceptance/step10b/README.md) pins the exact test names, production composition seams and fake boundaries. The [Step 10 live gate](../../../../acceptance/step10/README.md#live-linux-gate) pins the H5 invocation. Keep AC-8 through AC-10 on the shipped daemon and unit payload with the production verifier.

Ordinary Linux builds do not need a user manager, broker, Podman installation or agent CLI. The verification child with the `step10b_placement` tag supplies a fake procfs to the production verifier. The Unix broker proof keeps actual HTTP framing and observes persisted startup session evidence. The watchdog fake gives the container process a lifecycle independent of the local exec client.
