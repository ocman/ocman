# Coordinate Factory work across projects

Status: retired. The built-in Factory was removed. Factory is now an external plugin that owns its own design; see [ADR 0032](0032-run-factory-as-an-external-plugin.md). This record describes the former implementation.

A Work Epic owns an explicitly admitted set of local projects while retaining its original Epic project as the permanent default. Every executable Issue targets one project; Factory keeps workspace, checkpoint, Delivery, and pull-request lineage per `(Epic, project)`, creates Project Deliveries progressively, and uses forge-observed merge gates when downstream work requires an upstream Delivery to merge. Scope can expand only after human admission and local-execution acknowledgement. Execution remains sequential, and non-target write restrictions are agent policy rather than filesystem isolation.
