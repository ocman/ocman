import type { SessionDetail } from '../src/lib/api';
import { MOCK_SESSION, expect, makeCapabilitiesWithPort, test } from './fixtures';

test('composer reads reported usage from the owner-qualified conversation page', async ({ mockedPage: page }) => {
  const platform = 'r-box:opencode';
  const path = `/api/session/${MOCK_SESSION.id}`;
  const capabilities = makeCapabilitiesWithPort();
  capabilities.platforms.push({ ...capabilities.platforms[0], id: platform });
  capabilities.hosts.push({ ...capabilities.hosts[0], remoteId: 'box', remoteName: 'Build box' });
  await page.route('/api/capabilities', route => route.fulfill({ json: capabilities }));
  const reportedUsage: SessionDetail['reportedUsage'] = { used: 25_000, size: 50_000, cost: { amount: 0.125, currency: 'credits' }, observedAt: 1 };
  const infoRequests: string[] = [];
  await page.route(/\/api\/session\/[^/]+\/info(?:\?|$)/, route => {
    infoRequests.push(route.request().url());
    return route.fulfill({ json: { session: MOCK_SESSION } });
  });
  await page.route(url => url.pathname === path, route => {
    expect(new URL(route.request().url()).searchParams.get('platform')).toBe(platform);
    return route.fulfill({ json: {
      session: { ...MOCK_SESSION, platform, remoteId: 'box', liveConnection: true },
      messages: [], parts: [], totalMessages: 0,
      reportedUsage,
    } });
  });

  await page.goto(`/session/${MOCK_SESSION.id}?platform=${encodeURIComponent(platform)}`);
  const composer = page.getByTestId('conversation-composer');
  await expect(composer.getByRole('button', { name: '25.0K (50%)' })).toBeVisible({ timeout: 15_000 });
  await expect(composer.getByRole('button', { name: '0.125 credits' })).toBeVisible();
  expect(infoRequests).toEqual([]);
});
