# Build Factory as a native Issue graph

Status: retired. The built-in Factory was removed. Factory is now an external plugin that owns its own design; see [ADR 0032](0032-run-factory-as-an-external-plugin.md). This record describes the former implementation.

Factory owns Epics, composable Mols, typed Issues, dependencies, attempts, Formulas, immutable Plan manifests, and provenance in ocman's state rather than integrating an external issue tracker. This permits atomic revision-bound materialization and outcome-sensitive scheduling under one authority boundary; the trade-off is that ocman owns these semantics and provides no compatibility or migration for the discarded Factory implementation.
