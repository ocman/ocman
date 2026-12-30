# Separate lifecycle, requirement, outcome, and dispatch state

Status: retired. The built-in Factory was removed. Factory is now an external plugin that owns its own design; see [ADR 0032](0032-run-factory-as-an-external-plugin.md). This record describes the former implementation.

Factory records Issue lifecycle status, closure outcome, requirement classification, and derived dispatch state as separate concepts. This avoids treating closure as success or dependency waiting as lifecycle, permits conditional failure branches and accurate progress, and accepts a more explicit transition model in exchange for preventing ambiguous scheduling behavior.
