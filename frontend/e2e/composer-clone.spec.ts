import { test, expect, mockSessionWithLiveConnection, makeCapabilitiesWithPort } from './fixtures';
import { mockDraftRoutes, storedText } from './draft-routes';

for (const width of [1280, 390]) test(`saved clone draft reloads and retries setup at ${width}px`, async ({ mockedPage: page }) => {
  await page.setViewportSize({ width, height: 844 });
  const source = mockSessionWithLiveConnection();
  const target = { remoteId: 'clone-box', remoteName: 'Build box', platform: 'r-clone-box:opencode', dir: '' };
  const url = 'https://example.com/Org/Repo.git';
  const destination = '/chosen/repo';
  const capabilities = makeCapabilitiesWithPort();
  capabilities.platforms.push({ ...capabilities.platforms[0], id: target.platform });
  capabilities.hosts.push({ ...capabilities.hosts[0], remoteId: target.remoteId, remoteName: target.remoteName });
  await page.route('**/api/capabilities', (route) => route.fulfill({ json: capabilities }));
  await page.route('**/api/sessions/resolve-targets', (route) => route.fulfill({ json: {
    candidates: [{ remoteId: 'local', remoteName: 'This machine', platform: source.platform, dir: source.directory }], remotes: [target], cloneUrl: url,
  } }));
  await page.route('**/api/sessions/prepare', (route) => {
    const request = route.request().postDataJSON();
    const remote = request.remoteId === target.remoteId;
    if (remote && !request.pendingClone) return route.fulfill({ status: 404, body: 'Location does not exist' });
    return route.fulfill({ json: {
      platform: request.platform || source.platform,
      defaultAgent: 'build', agents: [{ name: 'build' }], commands: [], liveConnection: true,
      models: { hasProviders: true, models: remote ? [{ provider: 'remote', model: 'review', modelName: 'Remote Review', isAvailable: true }] : [] },
    } });
  });
  await page.route('**/api/git/info*', (route) => route.fulfill({ json: {} }));
  await page.route('**/api/worktree/list*', (route) => route.fulfill({ json: { worktrees: [] } }));
  const starts: unknown[] = [];
  const retries: unknown[] = [];
  const draftId = 'ocm_12345678-1234-1234-1234-123456789abc';
  let sessionId = '';
  await mockDraftRoutes(page, (request) => {
    starts.push(request);
    return { setupError: 'Clone failed: check remote credentials' };
  }, (request, id) => {
    retries.push(request);
    sessionId = id;
    return { sessionId: id, platform: target.platform, remoteId: target.remoteId, directory: destination, firstMessageSent: true, firstMessageError: '' };
  }, [{ id: draftId, phase: 'draft', steps: {}, createdAt: Date.now(), metadata: {
    draftId, directory: destination, remoteId: target.remoteId, platform: target.platform,
    text: 'Continue on the build box', target: 'current', model: 'remote/review',
    clone: { url, source: { directory: source.directory, remoteId: 'local' } },
  } }]);
  await page.route(/\/api\/session\/ocm_[^/?]+(\?|$)/, (route) => route.fulfill({ json: {
    session: { ...source, id: sessionId, directory: destination, platform: target.platform, remoteId: target.remoteId }, messages: [], parts: [], totalMessages: 0,
  } }));

  await page.goto(`/session/${draftId}?dir=${encodeURIComponent(destination)}&platform=${encodeURIComponent(target.platform)}&remoteId=${target.remoteId}&draftId=${draftId}`);
  const composer = page.getByTestId('conversation-composer').getByRole('textbox');
  await expect(composer).toHaveValue('Continue on the build box');
  expect(starts).toHaveLength(0);
  // The composer can show the text before the browser commits its draft write.
  await expect.poll(async () => (await storedText(page, draftId))?.text).toBe('Continue on the build box');
  await page.reload();
  await expect(composer).toHaveValue('Continue on the build box');
  await expect(page.getByText(`On first submission, clone ${url}`, { exact: false })).toBeVisible();
  await expect(page.getByTestId('conversation-composer').getByRole('button', { name: 'Remote Review' })).toBeVisible();
  await composer.press('Enter');
  const failure = page.getByRole('alert').filter({ hasText: 'Clone failed' });
  await expect(failure).toBeVisible();
  await expect(composer).toHaveValue('');
  await expect(page.getByTestId('pending-prompt')).toHaveText('Continue on the build box');
  expect(starts).toHaveLength(1);
  await failure.getByRole('button', { name: 'Retry' }).click();
  await expect(page).toHaveURL(new RegExp(`/session/${draftId}$`));
  expect(starts).toHaveLength(1);
  expect(starts[0]).toMatchObject({ directory: destination, remoteId: target.remoteId, platform: target.platform, cloneUrl: url, worktree: false, send: { message: 'Continue on the build box', model: 'remote/review' } });
  expect(retries).toEqual(starts);
});

test('browser Back submits from the original checkout after switching machines', async ({ mockedPage: page }) => {
  const source = mockSessionWithLiveConnection();
  const target = { remoteId: 'history-box', remoteName: 'History box', platform: 'r-history-box:opencode', dir: '/remote/repo' };
  const capabilities = makeCapabilitiesWithPort();
  capabilities.platforms.push({ ...capabilities.platforms[0], id: target.platform });
  capabilities.hosts.push({ ...capabilities.hosts[0], remoteId: target.remoteId, remoteName: target.remoteName });
  await page.route('**/api/capabilities', (route) => route.fulfill({ json: capabilities }));
  await page.route('**/api/sessions/resolve-targets', (route) => route.fulfill({ json: {
    candidates: [{ remoteId: 'local', remoteName: 'This machine', platform: source.platform, dir: source.directory }, target], remotes: [target],
  } }));
  await page.route('**/api/sessions/prepare', (route) => route.fulfill({ json: {
    platform: route.request().postDataJSON().platform || source.platform,
    defaultAgent: 'build', agents: [{ name: 'build' }], commands: [], models: { hasProviders: true, models: [] }, liveConnection: true,
  } }));
  await page.route('**/api/git/info*', (route) => route.fulfill({ json: {} }));
  await page.route('**/api/worktree/list*', (route) => route.fulfill({ json: { worktrees: [] } }));
  await page.route('**/api/sessions/start', (route) => route.fulfill({ json: {
    sessionId: 'history-created', platform: source.platform, remoteId: 'local', directory: source.directory, firstMessageSent: true, firstMessageError: '',
  } }));
  await page.route(/\/api\/session\/history-created(\?|$)/, (route) => route.fulfill({ json: {
    session: { ...source, id: 'history-created' }, messages: [], parts: [], totalMessages: 0,
  } }));
  await page.goto(`/session/new?dir=${encodeURIComponent(source.directory)}&platform=${source.platform}&draftId=clone-history`);
  const composer = page.getByTestId('conversation-composer').getByRole('textbox');
  await composer.fill('Keep working in the original checkout');
  await page.getByRole('combobox', { name: 'Session machine' }).click();
  await page.getByRole('option', { name: 'History box', exact: true }).click();
  await expect(page).toHaveURL(/remoteId=history-box/);
  await page.goBack();
  await expect(page).not.toHaveURL(/remoteId=history-box/);
  await expect(page.getByText('On first submission, clone', { exact: false })).not.toBeVisible();
  await expect(composer).toHaveValue('Keep working in the original checkout');
  const start = page.waitForRequest((request) => request.url().endsWith('/api/sessions/start') && request.method() === 'POST');
  await composer.press('Enter');
  const request = (await start).postDataJSON();
  expect(request).toMatchObject({ directory: source.directory, remoteId: 'local', send: { message: 'Keep working in the original checkout' } });
  expect(request).not.toHaveProperty('cloneUrl');
  await expect(page).toHaveURL(/\/session\/history-created$/);
});
