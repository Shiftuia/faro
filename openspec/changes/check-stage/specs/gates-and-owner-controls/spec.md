## MODIFIED Requirements

### Requirement: One open gate, opened by a typed input (INV-15)
A task SHALL have at most one open gate, `decision` (an agent's `blocked` result) or `failure` (an exhausted ladder, the breaker, a delivery rejection or a failed check), opened only from a typed input, never inferred from prose; a failed check's gate SHALL carry context source `check` with the result's `log_tail`, and its question the tail's last line.

#### Scenario: Gate kinds (step3: TestGatesFollowGateKinds, TestRule5DecisionGateFromGateKinds)
- **WHEN** an agent reports `blocked`; a stage fails past its ladder
- **THEN** one `decision` gate with the agent's question and options; one `failure` gate with its context and run id; the task is `blocked`

#### Scenario: A failed check (step10: TestCheckFailureOpensAFailureGateWithTheLogTail)
- **WHEN** a check result `failed` takes an edge to a failure gate
- **THEN** one `failure` gate naming the check run, its context source `check` with the stored `log_tail`, its question holding the tail's last line; the task is `blocked`
