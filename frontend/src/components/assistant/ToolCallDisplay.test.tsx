// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest';
import { act, render, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { MemoryRouter } from 'react-router-dom';


const printing = { isPrinting: false, collapse: false };
vi.mock('../../lib/useIsPrinting', () => ({ useIsPrinting: () => printing.isPrinting }));
vi.mock('../../lib/printCollapseContext', async (orig) => ({
  ...(await orig<typeof import('../../lib/printCollapseContext')>()),
  usePrintCollapse: () => printing.collapse,
}));

vi.mock('../PluginToolConfirmation', () => ({
  PluginToolConfirmationCard: ({ owner, pluginId, confirmationId }: { owner: string; pluginId: string; confirmationId: string }) =>
    <span data-testid="plugin-tool-confirmation">{`${owner}/${pluginId}/${confirmationId}`}</span>,
}));

import { ToolCallDisplay } from './ToolCallDisplay';
import { PreviewOwnerContext } from '../../lib/previews';
import { useUiStore } from '../../lib/uiStore';

type Props = ComponentProps<typeof ToolCallDisplay>;
const renderTool = (p: Partial<Props>) =>
  // ToolCallDisplay only reads toolName/argsText/artifact/result off the props.
  render(<ToolCallDisplay {...({ toolName: 'bash', ...p } as Props)} />, { wrapper: MemoryRouter });

describe('ToolCallDisplay bash output', () => {

  it('labels Code Mode MCP calls and preserves the expandable code and result', () => {
    const code = "return await tools['chrome-devtools'].list_pages({});";
    renderTool({ toolName: 'execute', argsText: `completed\n${JSON.stringify({ code })}`, result: 'Page list' });
    const button = screen.getByRole('button', { name: 'MCP chrome-devtools.list_pages' });
    expect(screen.queryByText(/code=/)).not.toBeInTheDocument();
    fireEvent.click(button);
    expect(screen.getByText('Page list')).toBeInTheDocument();
    expect(screen.getByText(/return await tools/)).toBeInTheDocument();
  });

  afterEach(() => useUiStore.setState({ compactToolCalls: false }));

  it('opens a running command before output arrives and shows updates until it finishes', async () => {
    const user = userEvent.setup();
    const { rerender } = renderTool({ argsText: 'running\necho hi' });
    const toggle = screen.getByRole('button', { name: 'Show live output' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Waiting for output…')).not.toBeInTheDocument();

    await user.tab();
    expect(toggle).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Waiting for output…')).toBeVisible();

    rerender(<ToolCallDisplay {...({ toolName: 'bash', argsText: 'running\necho hi', result: '\x1b[32mhi\x1b[0m' } as Props)} />);
    const output = screen.getByRole('region', { name: 'Live command output' });
    expect(within(output).getByText('hi')).toHaveClass('oc-ansi-fg-green');
    expect(screen.queryByText('Waiting for output…')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Collapse output' }));
    expect(output).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show live output' }));

    rerender(<ToolCallDisplay {...({ toolName: 'bash', argsText: 'completed\necho hi', result: 'hi\ndone' } as Props)} />);
    expect(screen.getByTestId('shell-output-block')).toHaveTextContent('hi done');
    expect(screen.queryByRole('button', { name: 'Show live output' })).not.toBeInTheDocument();
  });

  it('keeps the last rendered output offscreen and catches up on reentry', () => {
    let notify: (visible: boolean) => void = () => { throw new Error('Output is not being observed'); };
    const observe = vi.fn();
    const disconnect = vi.fn();
    vi.stubGlobal('IntersectionObserver', class {
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
        notify = (isIntersecting) => callback([{ isIntersecting }]);
      }
      observe = observe;
      disconnect = disconnect;
    });
    try {
      const props = { toolName: 'bash', argsText: 'running\necho hi' } as Props;
      const { rerender, unmount } = renderTool({ ...props, result: 'first line' });
      fireEvent.click(screen.getByTestId('shell-output-block'));
      expect(observe).toHaveBeenCalled();
      expect(screen.getByText('first line')).toBeVisible();
      act(() => notify(false));
      rerender(<ToolCallDisplay {...props} result={'first line\nsecond line'} />);
      expect(screen.getByText('first line')).toBeInTheDocument();
      expect(screen.queryByText(/second line/)).not.toBeInTheDocument();

      act(() => notify(true));
      expect(screen.getByText(/second line/)).toBeVisible();
      unmount();
      expect(disconnect).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('previews 5000 characters and shows the full output on request', () => {
    const output = `${'a'.repeat(5000)}LAST`;
    renderTool({
      argsText: JSON.stringify({ command: 'many-characters' }),
      result: output,
    });

    expect(screen.getByTestId('shell-output-block').textContent).not.toContain('LAST');
    fireEvent.click(screen.getByRole('button', { name: 'Show full output' }));
    expect(screen.getByTestId('shell-output-block').textContent).toContain('LAST');
  });
});

describe('ToolCallDisplay permission approval lock', () => {
  const approvedBash = (approval: Record<string, unknown>) => ({
    argsText: 'completed\nrm -rf /tmp/foo',
    artifact: { ocmanApprovals: [approval] },
    result: 'gone',
  });

  it('shows a user approval on keyboard focus', async () => {
    renderTool(
      approvedBash({ permission: 'bash', patterns: ['pnpm test'], reasoning: '', approvedBy: 'user' }),
    );

    act(() => screen.getByRole('button', { name: 'Approved by user' }).focus());
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Approved by user');
  });

  it('names a plugin as the approver', async () => {
    renderTool({
      argsText: 'completed\npnpm test',
      artifact: { ocmanApprovals: [
        { permission: 'bash', patterns: ['pnpm test'], reasoning: '', approvedBy: 'plugin' },
        { permission: 'external_directory', patterns: ['/tmp'], reasoning: '', approvedBy: 'user' },
      ] },
    });

    act(() => screen.getByRole('button', { name: 'Approved by user and plugin' }).focus());
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Approved by plugin');
  });

  it('shows the detail inline when printing', () => {
    printing.isPrinting = true;
    try {
      renderTool(approvedBash({ permission: 'bash', patterns: ['rm -rf /tmp/foo'], reasoning: 'Temp dir only.', approvedBy: 'ai' }));
      expect(screen.getByTestId('ai-approval-detail')).toHaveTextContent('Temp dir only.');
      expect(screen.queryByRole('button', { name: 'Approved by AI' })).toBeNull();
    } finally {
      printing.isPrinting = false;
    }
  });

  it('renders an unmatched approval as a lock without audit text', async () => {
    const user = userEvent.setup();
    renderTool({
      toolName: 'ocman:auto-approved',
      argsText: '',
      artifact: { ocmanApprovals: [{ permission: 'edit', patterns: ['/repo/a.ts'], reasoning: 'Scoped edit.', approvedBy: 'ai' }] },
    });

    expect(screen.queryByText('Permission approved by AI')).not.toBeInTheDocument();
    await user.hover(screen.getByRole('button', { name: 'Approved by AI' }));
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Scoped edit.');
  });

  it('ignores malformed approval artifacts', () => {
    const { container } = renderTool({
      argsText: 'completed\necho safe',
      artifact: { ocmanApprovals: [{ permission: 'bash', patterns: 'echo safe', approvedBy: 'user' }] },
    });

    expect(container.querySelector('.oc-approval-lock')).toBeNull();
  });

  it('locks muted-line tools too', () => {
    const { container } = renderTool({
      toolName: '__read__',
      argsText: 'Read /etc/hosts',
      artifact: { ocmanApprovals: [{ permission: 'external_directory', patterns: ['/etc/hosts'], reasoning: 'Read only.', approvedBy: 'ai' }] },
    });
    expect(container.querySelector('.oc-read-line')!.textContent).toBe('→Read /etc/hosts');
    expect(container.querySelector('.oc-approval-lock')).not.toBeNull();
    expect(container.querySelector('.oc-read-line')).toContainElement(screen.getByRole('button', { name: 'Approved by AI' }));
  });
});

describe('ToolCallDisplay expand toggles', () => {
  // Every expand/collapse affordance must be a real button: focusable,
  // Enter/Space-activatable and carrying its state in aria-expanded.
  const variants: [string, Partial<Props>][] = [
    ['a patch card', {
      toolName: 'apply_patch',
      argsText: 'completed\n*** Begin Patch\n*** Update File: a.ts\n-old\n+new\n*** End Patch',
      result: 'ok',
    }],
    ['an edit card', {
      toolName: 'edit',
      argsText: 'completed\n{"filePath":"a.ts"}',
      result: 'x'.repeat(600),
    }],
    ['a generic tool line', {
      toolName: 'custom_tool',
      argsText: 'completed\n{"input":"value"}',
      result: 'output',
    }],
  ];

  it.each(variants)('%s toggles from the keyboard', async (_label, props) => {
    const user = userEvent.setup();
    renderTool(props);

    const toggle = screen.getAllByRole('button', { expanded: false })[0];
    // An accessible name, so the toggle is announced as more than "button".
    expect(toggle.textContent?.trim()).not.toBe('');

    await user.tab();
    expect(toggle).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    await user.keyboard(' ');
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
  });

  it('leaves the always-visible task list header non-interactive', () => {
    const { container } = renderTool({
      toolName: 'todowrite',
      argsText: `completed\n${JSON.stringify({ todos: [{ content: 'Ship it', status: 'pending' }] })}`,
    });
    // The task list is never collapsed, so its header carries no toggle
    // at all rather than a mouse-only one that does nothing.
    expect(container.querySelector('.oc-tool-header')!.tagName).toBe('DIV');
    expect(screen.getByText('Ship it')).toBeTruthy();
  });
});

describe('ToolCallDisplay subagent task', () => {
  const subSession = (text: string) => ({
    messages: [{ id: 'sub-m1', sessionId: 'ses_sub', timeCreated: 1, data: { role: 'assistant' } }],
    parts: [{ id: 'sub-p1', messageId: 'sub-m1', sessionId: 'ses_sub', data: { type: 'text', text } }],
  });

  it.each([
    ['running', 'Running'],
    ['completed', 'Completed'],
    ['error', 'Error'],
  ])('renders %s tasks compactly by default', (status, statusTitle) => {
    const { container } = renderTool({
      toolName: '__task__',
      argsText: `${status}\nInspect implementation`,
      result: JSON.stringify({ taskId: 'ses_sub', taskOutput: '**Found** the relevant component' }),
    });

    const header = container.querySelector('.oc-tool-header')!;
    expect(header.children[0].textContent).toBe('Inspect implementation');
    expect(header.children[1].textContent).toBe(statusTitle);
    expect(screen.getByText('Found')).toBeTruthy();
    expect(container.querySelector('.oc-task-result strong')?.textContent).toBe('Found');
  });

  it('updates the latest activity and falls back when none is available', () => {
    const { rerender } = renderTool({
      toolName: '__task__',
      argsText: 'running\nInspect implementation',
      result: JSON.stringify({ taskId: 'ses_sub' }),
    });
    expect(screen.getByText('Waiting for activity...')).toBeTruthy();

    rerender(<ToolCallDisplay {...({
      toolName: '__task__',
      argsText: 'running\nInspect implementation',
      result: JSON.stringify({
        taskId: 'ses_sub',
        subSession: subSession('Found the first file'),
        liveTools: [{ toolName: 'Grep', summary: 'Searching for consumers' }],
      }),
    } as Props)} />);
    expect(screen.getByText('Grep: Searching for consumers')).toBeTruthy();
    expect(screen.queryByText('Waiting for activity...')).toBeNull();
  });

  it('expands and collapses the full markdown result by clicking the body', () => {
    const { container } = renderTool({
      toolName: '__task__',
      argsText: 'completed\nInspect implementation',
      result: JSON.stringify({ taskId: 'ses_sub', taskOutput: 'First line\n\nSecond line' }),
    });

    const sessionLink = screen.getByRole('link', { name: 'Open detailed subagent session' });
    expect(sessionLink.getAttribute('href')).toBe('/session/ses_sub');
    expect(screen.queryByRole('button', { name: 'Expand subagent task' })).toBeNull();
    const body = container.querySelector('.oc-task-result')!;
    expect(body.className).not.toContain('oc-task-result-expanded');

    fireEvent.click(body);
    expect(body.className).toContain('oc-task-result-expanded');
    fireEvent.keyDown(body, { key: 'Enter' });
    expect(body.className).not.toContain('oc-task-result-expanded');
  });

  it('strips task XML when truncation removed the closing tags', () => {
    const { container } = renderTool({
      toolName: '__task__',
      argsText: 'completed\nAudit auth and APIs',
      result: JSON.stringify({ taskOutput: '<task id="ses_sub" state="completed"> <task_result> ## Critical\nFinding' }),
    });

    expect(container.querySelector('.oc-task-result')?.textContent).toBe('Critical\nFinding');
    expect(container.querySelector('.oc-task-result')?.textContent).not.toContain('<task');
  });
});

describe('ToolCallDisplay artifact card', () => {
  const output = JSON.stringify({
    id: 'art 1', url: 'http://o/artifacts/art%201',
    items: [{ kind: 'file', name: 'a.png', url: '/x' }, { kind: 'link', url: 'https://x.test' }],
    markdown: '[Build [report]](http://o/artifacts/art%201)\n- [a.png](/x)',
  });

  it('keeps intent visible when the result becomes an artifact card', () => {
    renderTool({ toolName: 'ocman_artifacts', argsText: 'completed\n{"action":"create","intent":"Share the build report"}', result: output });
    expect(screen.getByTestId('artifact-tool-card')).toHaveTextContent('Share the build report');
  });

  it('falls back to the generic renderer while running, for other actions, or bad output', () => {
    renderTool({ toolName: 'ocman_artifacts', argsText: 'running\n{"action":"create"}', result: output });
    renderTool({ toolName: 'ocman_artifacts', argsText: 'completed\n{"action":"list"}', result: '{"artifacts":[]}' });
    renderTool({ toolName: 'ocman_artifacts', argsText: 'completed\n{}', result: 'not json' });
    renderTool({ toolName: 'other_artifacts', argsText: 'completed\n{}', result: output });
    expect(screen.queryByTestId('artifact-tool-card')).toBeNull();
  });
});

describe('ToolCallDisplay generic diff output', () => {
  it('highlights diff lines with the language of the file-path argument', async () => {
    const { container } = renderTool({
      toolName: 'custom_tool',
      argsText: 'completed\n{"filePath":"main.go"}',
      result: '  1    1   - func old() {}\n  2    2   + func next() {}',
    });
    fireEvent.click(screen.getByRole('button', { expanded: false }));
    await waitFor(() => expect(container.querySelectorAll('.oc-diff-code .hljs-keyword')).toHaveLength(2));
  });
});

describe('ToolCallDisplay plugin tool confirmations', () => {
  it('renders the consent card under any tool whose result carries the host marker', () => {
    const result = 'Confirmation required, nothing was changed.\n[[ocman:card type=plugin-tool-confirmation plugin=org.example.notes confirmation=tc_A1]]';
    render(<PreviewOwnerContext.Provider value="box"><ToolCallDisplay {...({ toolName: 'ocman_notes_delete', argsText: 'completed\n{"id":"n1"}', result } as Props)} /></PreviewOwnerContext.Provider>, { wrapper: MemoryRouter });
    expect(screen.getByTestId('plugin-tool-confirmation')).toHaveTextContent('box/org.example.notes/tc_A1');
  });

});
