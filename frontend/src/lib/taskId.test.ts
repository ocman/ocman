import { describe, it, expect } from 'vitest';
import { extractTaskId, isTaskTool, TASK_TOOL_NAMES } from './taskId';

describe('isTaskTool', () => {
  it('matches the four known task tool names', () => {
    expect(isTaskTool('task')).toBe(true);
    expect(isTaskTool('Task')).toBe(true);
    expect(isTaskTool('mcp_task')).toBe(true);
    expect(isTaskTool('mcp_Task')).toBe(true);
  });

  it('rejects unrelated tool names', () => {
    expect(isTaskTool('read')).toBe(false);
    expect(isTaskTool('TASK')).toBe(false); // case-sensitive on purpose
    expect(isTaskTool('')).toBe(false);
    expect(isTaskTool(undefined)).toBe(false);
    expect(isTaskTool(null)).toBe(false);
  });

  it('exposes the canonical name set as a frozen reference', () => {
    expect(TASK_TOOL_NAMES.size).toBe(4);
    expect(TASK_TOOL_NAMES.has('task')).toBe(true);
  });
});

describe('extractTaskId', () => {
  it('returns the empty string for a missing or empty state', () => {
    expect(extractTaskId(undefined)).toBe('');
    expect(extractTaskId(null)).toBe('');
    expect(extractTaskId({})).toBe('');
  });

  it('returns the Ocman child the server resolved', () => {
    expect(extractTaskId({ output: 'task_id: ses_native', metadata: { ocmanSessionId: 'ocm_child', sessionId: 'ses_native' } })).toBe('ocm_child');
  });

  it('never addresses a subagent by a native ID', () => {
    expect(extractTaskId({ output: 'task_id: ses_output_1' })).toBe('');
    expect(extractTaskId({ output: { task_id: 'ses_obj_1' } })).toBe('');
    expect(extractTaskId({ input: { task_id: 'ses_input_only' } })).toBe('');
    expect(extractTaskId({ metadata: { sessionId: 'ses_meta', taskId: 'ses_camel', task_id: 'ses_snake' } })).toBe('');
    expect(extractTaskId({ metadata: { ocmanSessionId: 'ses_native' } })).toBe('');
  });
});
