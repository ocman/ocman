// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import type { ComponentProps } from 'react';
import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { convertToolPart, type ToolPartContext } from '../../lib/convertToolPart';
import { ChildStatusContext, parseWorkflowAgents } from '../../lib/workflowAgents';
import { ToolCallDisplay } from './ToolCallDisplay';

const context = (): ToolPartContext => ({
  messageId: 'message', msgParts: [], msgPartsRaw: [], msgCompleted: 1,
  projectDirectory: '', pendingUserToolExecutionNotice: false,
});

function convert(tool: string, workflowAgents: unknown) {
  return convertToolPart(context(), {
    type: 'tool', tool, state: { status: 'completed', input: { script: 'x' }, output: 'Workflow launched', metadata: { workflowAgents } },
  }, 0, 'call').toolCall;
}

describe('workflow agents', () => {
  it('lists each agent under its phase with live status and a session link', () => {
    const call = convert('workflow', [
      { label: 'find:a', phase: 'Find', ocmanSessionId: 'ocm_a' },
      { label: 'find:b', phase: 'Find' },
      { label: 'verify:c', phase: 'Verify', ocmanSessionId: 'ocm_c' },
    ]);
    render(
      <MemoryRouter>
        <ChildStatusContext.Provider value={new Map([['ocm_a', 'busy'], ['ocm_c', 'done']])}>
          <ToolCallDisplay {...(call as unknown as ComponentProps<typeof ToolCallDisplay>)} />
        </ChildStatusContext.Provider>
      </MemoryRouter>,
    );
    const find = screen.getByRole('list', { name: 'Find' });
    expect(within(find).getByRole('link', { name: 'find:a' })).toHaveAttribute('href', '/session/ocm_a');
    expect(within(find).getByLabelText('Session status: Busy')).toBeInTheDocument();
    // Not bound yet: named, but nothing to open.
    expect(within(find).getByText('find:b')).toBeInTheDocument();
    expect(within(find).queryByRole('link', { name: 'find:b' })).toBeNull();
    const verify = screen.getByRole('list', { name: 'Verify' });
    expect(within(verify).getByLabelText('Session status: Done')).toBeInTheDocument();
  });

  it('leaves other tools and workflows without agents alone', () => {
    expect(convert('bash', [{ label: 'x' }]).artifact).toBeUndefined();
    expect(convert('workflow', undefined).artifact).toBeUndefined();
  });

  it('drops malformed entries and native session ids', () => {
    expect(parseWorkflowAgents('nope')).toEqual([]);
    expect(parseWorkflowAgents([null, 'x', { ocmanSessionId: 'agent-a' }])).toEqual([{ label: 'Agent', phase: '', ocmanSessionId: undefined }]);
  });
});
