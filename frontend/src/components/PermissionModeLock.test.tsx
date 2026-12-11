// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useLayoutEffect } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { DraftPermissionMode, PermissionModeLock } from './PermissionModeLock';
import { PERMISSION_MODES } from '../lib/permissionModes';

const getPermissionRules = vi.fn();
const setPermissionRules = vi.fn();
vi.mock('../lib/api', () => ({
  api: {
    getPermissionRules: (...args: unknown[]) => getPermissionRules(...args),
    setPermissionRules: (...args: unknown[]) => setPermissionRules(...args),
  },
}));

const planRules = PERMISSION_MODES.find((m) => m.id === 'plan')!.rules;

afterEach(() => {
  vi.restoreAllMocks();
  getPermissionRules.mockReset();
  setPermissionRules.mockReset();
});

beforeEach(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

describe('PermissionModeLock', () => {

  it("never commits the previous session's mode after switching sessions", async () => {
    getPermissionRules.mockResolvedValueOnce({ rules: planRules }).mockReturnValue(new Promise(() => {}));
    // Runs after commit, before passive effects: sees what the browser would paint.
    const committed: string[] = [];
    function Probe() {
      useLayoutEffect(() => { committed.push(document.body.innerHTML); });
      return null;
    }
    const { rerender } = render(<><PermissionModeLock sessionId="s1" /><Probe /></>);
    await screen.findByLabelText('Permission mode: Plan only');
    committed.length = 0;
    rerender(<><PermissionModeLock sessionId="s2" /><Probe /></>);
    expect(committed.some((html) => html.includes('Plan only'))).toBe(false);
  });

  it('retains the previous mode and permits retry if saving YOLO fails', async () => {
    getPermissionRules.mockResolvedValue({ rules: [] });
    setPermissionRules.mockRejectedValueOnce(new Error('save offline')).mockResolvedValueOnce(undefined);
    render(<PermissionModeLock sessionId="s1" />);
    await userEvent.click(await screen.findByLabelText('Permission mode: Default'));

    await userEvent.click(await screen.findByText('YOLO'));
    const lock = await screen.findByTitle('save offline');
    expect(lock).toHaveAccessibleName('Permission mode: Default');
    expect(lock).toBeEnabled();
    await userEvent.click(lock);
    await userEvent.click(await screen.findByText('YOLO'));
    await waitFor(() => expect(screen.getByLabelText('Permission mode: YOLO')).toBeInTheDocument());
  });

});

describe('DraftPermissionMode', () => {
  it('reports a preset without touching any session', async () => {
    const onChange = vi.fn();
    render(<DraftPermissionMode value="default" onChange={onChange} />);
    await userEvent.click(screen.getByLabelText('Permission mode: Default'));
    await userEvent.click(await screen.findByText('Plan only'));
    expect(onChange).toHaveBeenCalledWith('plan');
    expect(setPermissionRules).not.toHaveBeenCalled();
    expect(getPermissionRules).not.toHaveBeenCalled();
  });

  it('labels the selected mode and falls back to Default for unknown ids', () => {
    const { rerender } = render(<DraftPermissionMode value="auto-edit" onChange={vi.fn()} />);
    expect(screen.getByLabelText('Permission mode: Auto-accept edits')).toBeInTheDocument();
    rerender(<DraftPermissionMode value="bogus" onChange={vi.fn()} />);
    expect(screen.getByLabelText('Permission mode: Default')).toBeInTheDocument();
  });
});
