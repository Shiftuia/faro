# 0013 Acceptance first, across model families

## Context
A model family repeats its blind spots in its tests and its reviews, and an implementer who can edit the tests weakens them.

## Decision
A separate run writes the acceptance tests from the brief; the implementing run never edits `acceptance/` and reports a wrong test with evidence. Tests and code are written by different families, a family other than the code's gates spec and tests before code, and no family reviews its own code. Each brief assigns the models and the step result records them.

## Why not the alternative
Letting the implementer edit the oracle, or a family review its own code, hides regressions behind shared assumptions.
