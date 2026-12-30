import { afterEach, expect, it, vi } from 'vitest';
import { fetchJSON } from './api.requests';

afterEach(() => vi.unstubAllGlobals());

it.each([
  ['internal server error\n', 'internal server error (reference abc123def456)'],
  ['relay refused the upload', 'relay refused the upload'],
])('gives a hidden failure a reference to quote: %j', async (body, message) => {
  vi.stubGlobal('fetch', vi.fn(async () => new Response(body, { status: 500, headers: { 'X-Ocman-Request-Id': 'abc123def456' } })));
  await expect(fetchJSON('/api/x')).rejects.toMatchObject({ message, status: 500, requestId: 'abc123def456' });
});
