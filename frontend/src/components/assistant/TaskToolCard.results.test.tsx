// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { convertToolPart, type ToolPartContext } from '../../lib/convertToolPart';
import { TaskToolCard } from './TaskToolCard';

const footer = `\nagentId: a000000000000000d (use SendMessage with to: 'a000000000000000d', summary: '<5-10 word recap>' to continue this agent)
<usage>subagent_tokens: 15619
tool_uses: 1
duration_ms: 3349</usage>`;

function renderResult(output: string) {
  const context: ToolPartContext = { messageId: 'message', msgParts: [], msgPartsRaw: [], msgCompleted: 1, projectDirectory: '', pendingUserToolExecutionNotice: false };
  const { toolCall } = convertToolPart(context, { type: 'tool', tool: 'task', state: { status: 'completed', input: { description: 'Review' }, output } }, 0, 'call');
  return { ...render(<MemoryRouter><TaskToolCard argsText={toolCall.argsText} result={toolCall.result} timeInfo={null} /></MemoryRouter>), converted: JSON.parse(toolCall.result!) };
}

describe('Claude Agent result details', () => {
  it.each(['**Done**', 'x'.repeat(6000)])('unwraps v2 subagent results before truncating', (answer) => {
    const { container } = renderResult(`<subagent sessionID="ses_child" state="completed">\n${answer}\n</subagent>`);
    expect(container.textContent).not.toContain('<subagent');
    expect(container.textContent).not.toContain('</subagent>');
    expect(screen.getByRole('button', { name: 'Expand subagent task result' })).toHaveTextContent(answer.startsWith('**') ? 'Done' : 'x'.repeat(100));
  });

  it('retains metadata even when a long answer is truncated', () => {
    renderResult('x'.repeat(6000) + footer);
    expect(screen.getByText('Task details').closest('details')).toHaveTextContent('15619');
    expect(screen.getByRole('button', { name: 'Expand subagent task result' })).not.toHaveTextContent('agentId');
  });

});

