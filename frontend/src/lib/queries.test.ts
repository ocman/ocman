import { describe, it, expect, vi, beforeEach } from 'vitest';
import { QueryClient } from '@tanstack/react-query';
import { insertProvisionalSession } from './queries';
import type { Session } from './api';

// Mock the api module.
vi.mock('./api', () => ({
  api: {
    sessions: vi.fn().mockResolvedValue([
      { id: 's1', platform: 'opencode', title: 'Test', status: 'done' },
    ]),
    projects: vi.fn().mockResolvedValue([
      { directory: '/tmp/foo', name: 'foo' },
    ]),
    activity: vi.fn().mockResolvedValue([
      { date: '2025-01-01', messages: 5 },
    ]),
    models: vi.fn().mockResolvedValue([
      { provider: 'openai', model: 'gpt-4', count: 10, tokensIn: 100, tokensOut: 200, cacheRead: 0, cacheWrite: 0 },
    ]),
    hourly: vi.fn().mockResolvedValue([
      { hour: 9, sessions: 3 },
    ]),
    hourlyTokens: vi.fn().mockResolvedValue([
      { datetime: '2025-01-01 09', provider: 'openai', model: 'gpt-4', tokensIn: 50, tokensOut: 100 },
    ]),
  },
}));

describe('insertProvisionalSession', () => {
  const row = (id: string, directory = '/repo/a'): Session =>
    ({ id, directory, platform: 'opencode', title: '', status: 'waiting' }) as Session;

  let client: QueryClient;
  beforeEach(() => {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  it('does not duplicate a session already present', () => {
    client.setQueryData<Session[]>(['sessions', {}], [row('dup')]);
    insertProvisionalSession(client, row('dup'));
    expect(client.getQueryData<Session[]>(['sessions', {}])).toHaveLength(1);
  });

  it('skips lists scoped to a different directory', () => {
    client.setQueryData<Session[]>(['sessions', { dir: '/repo/b' }], [row('b1', '/repo/b')]);
    insertProvisionalSession(client, row('new', '/repo/a'));
    expect(client.getQueryData<Session[]>(['sessions', { dir: '/repo/b' }])).toHaveLength(1);
  });

  it('leaves an empty (never-fetched) cache untouched', () => {
    insertProvisionalSession(client, row('new'));
    expect(client.getQueryData<Session[]>(['sessions', {}])).toBeUndefined();
  });

  it('keeps new plugin sessions out of the filtered palette before refresh', () => {
    const filtered = ['sessions', { limit: 100, excludePluginSessions: 1 }];
    const unfiltered = ['sessions', { limit: 100 }];
    const existing = row('existing');
    const pluginSession: Session = { ...row('new-plugin'), origin: 'plugin' };
    client.setQueryData(filtered, [existing]);
    client.setQueryData(unfiltered, [existing]);

    insertProvisionalSession(client, pluginSession);

    expect(client.getQueryData(filtered)).toEqual([existing]);
    expect(client.getQueryData(unfiltered)).toEqual([pluginSession, existing]);
  });
});
