// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { ToolCallDisplay } from './ToolCallDisplay';
import { useUiStore } from '../../lib/uiStore';

type Props = ComponentProps<typeof ToolCallDisplay>;
const output = '(no output)\n\nCommand exceeded timeout of 120000 ms. Retry with a larger timeout if the command is expected to take longer.\n\nTimed out before completion';
const envelope = `<shell id="sh_test" state="completed" command="go test -cover ./... > tests.log 2>&1">\n${output}\n</shell>`;

describe('v2 shell envelopes', () => {
  afterEach(() => useUiStore.setState({ compactToolCalls: false }));

  it('keeps compact output expandable', () => {
    useUiStore.setState({ compactToolCalls: true });
    render(<ToolCallDisplay {...({ toolName: 'functions_shell', argsText: 'completed', result: envelope } as Props)} />);
    expect(screen.queryByTestId('shell-output-block')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^\$ go test/ }));
    expect(screen.getByTestId('shell-output-block')).toHaveTextContent('Timed out before completion');
    expect(screen.getByTestId('shell-output-block').textContent).toContain('$ go test -cover ./... > tests.log 2>&1');
    fireEvent.click(screen.getByRole('button', { name: /^\$ go test/ }));
    expect(screen.queryByTestId('shell-output-block')).not.toBeInTheDocument();
  });

});
