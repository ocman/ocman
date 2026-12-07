// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { ToolCallDisplay } from './ToolCallDisplay';
import { useUiStore } from '../../lib/uiStore';

type Props = ComponentProps<typeof ToolCallDisplay>;

describe('user quick shell output', () => {
  afterEach(() => useUiStore.setState({ compactToolCalls: false }));

  it('lets the user hide and reopen their own running command output', () => {
    render(<ToolCallDisplay {...({
      toolName: 'bash', argsText: 'running\n@user-executed-tool\npwd', result: '/workspace',
    } as Props)} />);
    fireEvent.click(screen.getByRole('button', { name: 'Collapse output' }));
    expect(screen.queryByRole('region', { name: 'Live command output' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show live output' }));
    expect(screen.getByRole('region', { name: 'Live command output' })).toHaveTextContent('/workspace');
  });

});
