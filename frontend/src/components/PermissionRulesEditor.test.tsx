// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { PermissionRulesEditor } from './PermissionRulesEditor';
import type { PermissionRule } from '../lib/api.types';

describe('PermissionRulesEditor', () => {

  it('applies a preset on click', async () => {
    const onChange = vi.fn();
    render(<PermissionRulesEditor rules={[]} onChange={onChange} />);
    await userEvent.click(screen.getByText('Plan only'));
    expect(onChange).toHaveBeenCalledWith([
      { permission: 'edit', pattern: '*', action: 'deny' },
      { permission: 'bash', pattern: '*', action: 'deny' },
    ]);
  });

  it('removes a rule', async () => {
    const rules: PermissionRule[] = [{ permission: 'bash', pattern: '*', action: 'allow' }];
    const onChange = vi.fn();
    render(<PermissionRulesEditor rules={rules} onChange={onChange} />);
    await userEvent.click(screen.getByLabelText('Remove rule 1'));
    expect(onChange).toHaveBeenCalledWith([]);
  });

});
