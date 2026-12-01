import { expect, it, vi } from 'vitest';
import { fetchJSON } from './api.requests';
import { lookupSessionIdentity, resolveLegacySession, resolveSessionLink } from './sessionIdentity';

vi.mock('./api.requests', async (original) => ({
  ...await original<typeof import('./api.requests')>(),
  fetchJSON: vi.fn().mockResolvedValue({}),
}));

it('keeps owner-qualified links separate from ordinary and legacy scopes', async () => {
  const { signal } = new AbortController();
  await resolveSessionLink('ocm_id', 'r-owner:cnx_key', signal);
  await lookupSessionIdentity('ocm_id', 'cnx_key', signal);
  await resolveLegacySession('native', 'cnx_key', signal);

  expect(vi.mocked(fetchJSON).mock.calls).toEqual([
    ['/api/session-identity?id=ocm_id&ownerPlatform=r-owner%3Acnx_key', signal],
    ['/api/session-identity?id=ocm_id&platform=cnx_key', signal],
    ['/api/session-identity?nativeId=native&platform=cnx_key', signal],
  ]);
});
