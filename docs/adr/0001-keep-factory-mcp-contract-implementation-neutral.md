# Keep the Factory MCP contract implementation-neutral

Status: retired. The built-in Factory was removed. Factory is now an external plugin that owns its own design; see [ADR 0032](0032-run-factory-as-an-external-plugin.md). This record describes the former implementation.

The single Factory MCP tool and globally installed Factory skill expose native Epics, Mols, Issues, Plans, Formulas, and domain-level errors. Operational details are excluded from model-facing schemas and results so agents do not couple to storage, filesystem, or process internals; agents use the tool's `help` action for its current contract.
