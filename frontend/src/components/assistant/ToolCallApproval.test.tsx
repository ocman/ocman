// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { ToolCallDisplay } from './ToolCallDisplay';
import { useUiStore } from '../../lib/uiStore';
import { toolApprovals } from './toolApprovals';

type Props = ComponentProps<typeof ToolCallDisplay>;
const approval = { permission: 'bash', patterns: ['pnpm test'], reasoning: 'Run the project tests.', approvedBy: 'ai' };
const renderTool = (props: Partial<Props>) => render(<ToolCallDisplay {...({
  toolName: 'bash', argsText: 'completed\n@time:10000,14500\npnpm test', result: 'passed',
  artifact: { ocmanApprovals: [approval] }, ...props,
} as Props)} />);

afterEach(() => useUiStore.setState({ compactToolCalls: false }));

describe('inline approval locks', () => {
  it.each([
    null, [], 'untrusted', {}, { ocmanApprovals: {} },
    { ocmanApprovals: [null, [], 'invalid', {}, { ...approval, patterns: [1] }, { ...approval, approvedBy: 'other' }] },
  ])('rejects invalid approval artifacts %j', artifact => {
    expect(toolApprovals(artifact)).toEqual([]);
  });

  it('keeps long file paths below the approved heading, not before the lock', () => {
    useUiStore.setState({ compactToolCalls: true });
    renderTool({ toolName: 'edit', argsText: 'completed\n@time:10000,14500\nsrc/deeply/nested/example.ts' });
    const lock = screen.getByRole('button', { name: 'Approved by AI' });
    expect(lock.previousElementSibling).toHaveTextContent('Patching 1 file 4.5s');
    expect(lock.previousElementSibling).not.toHaveTextContent('src/deeply/nested/example.ts');
    expect(screen.getByText('src/deeply/nested/example.ts')).toBeVisible();
  });

  it.each([
    ['custom_tool', 'completed\n{"input":"value"}'],
    ['edit', 'completed\nsrc/example.ts'],
    ['apply_patch', 'completed\n*** Begin Patch\n*** Add File: a.ts\n+hello\n*** End Patch'],
  ])('keeps the %s lock outside the output toggle', (toolName, argsText) => {
    renderTool({ toolName, argsText });
    const lock = screen.getByRole('button', { name: 'Approved by AI' });
    const toggle = lock.previousElementSibling!.querySelector('button')!;
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(lock);
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
  });
});
