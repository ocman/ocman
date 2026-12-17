/**
 * Tool names that produce a subagent / task call. The frontend has to
 * recognise both the original (`task` / `Task`) and the MCP-prefixed
 * variants (`mcp_task` / `mcp_Task`) so renaming the upstream tool
 * does not break the live preview / subagent navigation.
 */
export const TASK_TOOL_NAMES: ReadonlySet<string> = new Set([
  'task',
  'mcp_task',
  'Task',
  'mcp_Task',
]);

/**
 * Returns true when the given tool name represents a subagent task
 * call. Centralised so the matching list lives in one place.
 */
export function isTaskTool(toolName: string | undefined | null): boolean {
  return !!toolName && TASK_TOOL_NAMES.has(toolName);
}

/**
 * Extract the subagent's Ocman session ID from the `state` block of a
 * task tool part. The server resolves the native child the platform
 * reported and records it as `state.metadata.ocmanSessionId`; native
 * IDs in the tool payload are provider data and never addresses.
 *
 * Returns the empty string until the child is bound — callers treat
 * the empty string as "not yet known".
 */
export function extractTaskId(state: Record<string, unknown> | undefined | null): string {
  const meta = state?.metadata as Record<string, unknown> | undefined;
  const id = meta?.ocmanSessionId;
  return typeof id === 'string' && id.startsWith('ocm_') ? id : '';
}
