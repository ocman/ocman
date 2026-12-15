// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { sessionApi } from './api.sessions';
import type { Session } from './api.session.types';
import { archiveOnboardingSessions } from './archiveOnboardingSessions';

const account = { id: 'local-account', name: 'Account', kind: 'tool', enabled: true, isDefault: true, status: 'ready', configuration: 'existing', directory: '/config' } as const;
const midnight = new Date().setHours(0, 0, 0, 0);
const older = { platform: account.id, id: 'old', timeUpdated: midnight - 1, status: 'waiting' } as Session;

afterEach(() => vi.restoreAllMocks());

it('archives even one older session but protects activity, pins and other accounts', async () => {
  const excluded = [{ pinned: true }, { archived: true }, { status: 'busy' }, { pendingQuestion: true }, { pendingPermission: true }, { backgroundTaskCount: 1 }, { snoozedUntil: midnight + 86400000 }, { platform: 'other' }, { remoteId: 'other' }, { timeUpdated: midnight }];
  vi.spyOn(sessionApi, 'sessions').mockResolvedValue([older, ...excluded.map(row => ({ ...older, ...row } as Session))]);
  const archive = vi.spyOn(sessionApi, 'archiveSession').mockResolvedValue({ ok: true });
  await archiveOnboardingSessions([account]);
  expect(archive).toHaveBeenCalledExactlyOnceWith(account.id, older.id, older.timeUpdated);
});

it('keeps setup retryable after an archive failure', async () => {
  vi.spyOn(sessionApi, 'sessions').mockResolvedValue([older]);
  vi.spyOn(sessionApi, 'archiveSession').mockRejectedValue(new Error('Offline'));
  await expect(archiveOnboardingSessions([account])).rejects.toThrow(/uncheck the archive option/);
});
