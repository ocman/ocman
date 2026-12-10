// @vitest-environment jsdom
import { act, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { fullCaps, makeSession, makeSessionDetail, renderSessionPage } from './harness';
import { sessionPermissionPolicy } from '../../../lib/sessionPermissionPolicy';
import { useUiStore } from '../../../lib/uiStore';

vi.mock('../../../lib/sessionPermissionPolicy', () => ({ sessionPermissionPolicy: { get: vi.fn().mockResolvedValue({ rules: [], requests: [] }), save: vi.fn() } }));

it('opens Ocman permissions from the palette without native rules or a live composer', async () => {
  renderSessionPage({
    sessionId: 'sess_1',
    detail: makeSessionDetail(makeSession({ liveConnection: false })),
    caps: { ...fullCaps(), permissionRules: false, composer: false },
  });
  await screen.findByTestId('assistant-thread');
  act(() => useUiStore.getState().dispatchCommand({ kind: 'scoped', id: 'scoped.permissions', label: 'permissions', description: 'Session approval rules' }));
  await screen.findByRole('dialog', { name: 'Session permissions' });
  expect(sessionPermissionPolicy.get).toHaveBeenCalledWith('sess_1', 'opencode');
});

it.each([
  { platformAllows: true, sessionAllows: false },
  { platformAllows: false, sessionAllows: undefined },
])('does not request rules on mount or refresh with capabilities $platformAllows/$sessionAllows', async ({ platformAllows, sessionAllows }) => {
  const getPermissionRules = vi.fn().mockRejectedValue(new Error('HTTP 501'));
  const session = { ...makeSession(), permissionRules: sessionAllows };
  renderSessionPage({
    detail: makeSessionDetail(session),
    caps: { ...fullCaps(), permissionRules: platformAllows },
    apiOverrides: { getPermissionRules },
  });
  await screen.findByTestId('assistant-thread');
  act(() => window.dispatchEvent(new Event('focus')));
  expect(getPermissionRules).not.toHaveBeenCalled();
  expect(screen.queryByRole('button', { name: /Permission mode/ })).not.toBeInTheDocument();
});

it.each([true, undefined])('reads and refreshes rules for a supported session (override %s)', async (permissionRules) => {
  const getPermissionRules = vi.fn().mockResolvedValue({ rules: [] });
  const session = { ...makeSession(), permissionRules };
  renderSessionPage({ detail: makeSessionDetail(session), apiOverrides: { getPermissionRules } });
  await screen.findByRole('button', { name: 'Permission mode: Default' });
  expect(getPermissionRules).toHaveBeenCalledExactlyOnceWith(session.id);
  await act(async () => { window.dispatchEvent(new Event('focus')); });
  expect(getPermissionRules).toHaveBeenCalledTimes(2);
});
