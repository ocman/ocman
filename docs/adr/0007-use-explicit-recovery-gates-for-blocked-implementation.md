# Use explicit Recovery Gates for blocked implementation

Status: retired. The built-in Factory was removed. Factory is now an external plugin that owns its own design; see [ADR 0032](0032-run-factory-as-an-external-plugin.md). This record describes the former implementation.

An implementation agent creates a Recovery Gate through Factory MCP only when it explicitly cannot safely continue. The Gate pauses and preserves its Attempt/session/worktree without consuming capacity; a human may resume it with a response, retry in a fresh Attempt, or cancel it. Ordinary permission prompts remain direct, while requests outside the selected profile create Authority Escalation Gates.
