import { QueryClient } from '@tanstack/react-query';
import { expect, it } from 'vitest';
import { beginForgeStatusRead, forgeStatusKey, publishForgeStatus } from './forgeItemStatus';

it('keeps the newest observation for the same owner, repository and item kind', () => {
  const client = new QueryClient();
  const item = { host: 'github.com', repo: 'team/app', number: 7, status: 'open', updatedAt: '2026-03-01' } as const;
  const slowRead = beginForgeStatusRead();
  const refreshed = { ...item, repo: 'Team/App', status: 'closed' } as const;
  publishForgeStatus(client, 'pr', 'local', refreshed, beginForgeStatusRead());
  publishForgeStatus(client, 'pr', 'local', item, slowRead);
  publishForgeStatus(client, 'pr', 'local', { ...item, updatedAt: '2026-02-01' }, beginForgeStatusRead());
  publishForgeStatus(client, 'issue', 'local', item, beginForgeStatusRead());
  publishForgeStatus(client, 'pr', 'remote', item, beginForgeStatusRead());

  expect(client.getQueryData(forgeStatusKey('pr', 'local', item))).toMatchObject({ status: 'closed' });
  expect(client.getQueryData(forgeStatusKey('issue', 'local', item))).toMatchObject({ status: 'open' });
  expect(client.getQueryData(forgeStatusKey('pr', 'remote', item))).toMatchObject({ status: 'open' });
});
