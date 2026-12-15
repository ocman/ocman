import { sessionApi } from './api.sessions';
import type { PlatformConnection } from './platformConnections';
import { queryClient } from './queryClient';

export async function archiveOnboardingSessions(connections: PlatformConnection[]) {
  const cutoff = new Date().setHours(0, 0, 0, 0);
  const accounts = new Set(connections.filter(c => c.enabled).map(c => c.id));
  try {
    const sessions = await sessionApi.sessions({ view: 'sidebar', limit: 0 });
    const older = sessions.filter(s => accounts.has(s.platform) && (!s.remoteId || s.remoteId === 'local') &&
      s.timeUpdated > 0 && s.timeUpdated < cutoff && !s.archived && !s.pinned && !s.snoozedUntil &&
      s.status !== 'busy' && !s.pendingPermission && !s.pendingQuestion && !s.backgroundTaskCount && !s.backgroundServiceCount);
    for (let i = 0; i < older.length; i += 6) {
      const results = await Promise.allSettled(older.slice(i, i + 6).map(s => sessionApi.archiveSession(s.platform, s.id, s.timeUpdated)));
      if (results.some(result => result.status === 'rejected' || !result.value.ok)) throw new Error('Archive failed');
    }
  } catch {
    throw new Error('Could not archive all older sessions. Try again or uncheck the archive option to continue.');
  } finally {
    void queryClient.invalidateQueries({ queryKey: ['sessions'] });
  }
}
