import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection, mockStream, oceMessage } from './fixtures';

const artifact = {
  id: 'art-1', title: 'Build report', description: 'Nightly **build**', directory: '/home/user/projects/myapp', remoteId: 'local',
  createdAt: '2026-09-01T10:00:00Z',
  items: [
    { kind: 'file', name: 'log.txt', mime: 'text/plain', size: 11, url: '/api/artifacts/art-1/files/0' },
    { kind: 'link', url: 'https://ci.example/run/1', label: 'CI run' },
  ],
};

test('opens an embedded STL in the conversation without fetching it before the click', async ({ mockedPage: page, browserName }) => {
  const filePath = '/api/file/plate.4102444800.mac';
  const body = 'solid plate\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid plate\n';
  const requests: string[] = [];
  page.context().on('request', request => { requests.push(new URL(request.url()).pathname); });
  await page.route(/\/api\/file\/plate\.4102444800\.mac(?:\?.*)?$/, route => route.fulfill({ contentType: 'application/octet-stream', body }));
  const session = mockSessionWithLiveConnection();
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
    session, messages: [], parts: [], totalMessages: 0,
  } }));
  await mockStream(page, MOCK_SESSION.id, oceMessage({
    sessionId: MOCK_SESSION.id,
    role: 'assistant',
    text: `[Plate](${filePath} "model/stl")`,
  }).events);

  await page.goto(`/session/${MOCK_SESSION.id}`);
  const open = page.getByRole('button', { name: 'Preview 3D' });
  await expect(open).toBeVisible();
  await expect(page.getByRole('link', { name: 'Plate' })).toHaveAttribute('href', filePath);
  const viewerAssets = () => requests.filter(path => /\b(?:StlViewer|stl\.worker)(?:[-.]|$)/.test(path));
  expect(viewerAssets()).toEqual([]);
  expect(requests).not.toContain(filePath);

  await open.click();
  const viewer = page.getByRole('region', { name: '3D preview of Plate' });
  if (browserName === 'webkit') {
    await expect(viewer.getByText('Could not render STL. WebGL 2 may be unavailable.', { exact: false }).or(viewer.getByRole('button', { name: 'Reset view' }))).toBeVisible();
  } else {
    await expect(viewer.getByRole('button', { name: 'Reset view' })).toBeVisible();
    await expect(viewer.getByLabel('STL model')).toBeVisible();
  }
  expect(viewerAssets().some(path => path.includes('StlViewer'))).toBe(true);
  expect(viewerAssets().some(path => path.includes('stl.worker'))).toBe(true);
  expect(requests.filter(path => path === filePath)).toHaveLength(1);
  await page.getByRole('button', { name: 'Close 3D preview' }).click();
  await expect(viewer).toHaveCount(0);
});

test('loads the STL viewer, worker and owner-routed file only after Preview 3D', async ({ mockedPage: page, browserName }) => {
  const ownerPath = '/api/remote-resources/build-box/api/artifacts/art-1';
  const filePath = `${ownerPath}/files/0`;
  const body = 'solid plate\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid plate\n';
  const requests: string[] = [];
  page.context().on('request', request => { requests.push(new URL(request.url()).pathname); });
  await page.route(ownerPath, route => route.fulfill({ json: {
    ...artifact, items: [{ kind: 'file', name: 'plate.STL', mime: 'application/octet-stream', size: body.length, url: '/api/artifacts/art-1/files/0' }],
  } }));
  await page.route(filePath, route => route.fulfill({ contentType: 'application/octet-stream', body }));

  await page.goto('/artifacts/art-1?remoteId=build-box');
  const open = page.getByRole('button', { name: 'Preview 3D' });
  await expect(open).toBeVisible();
  const viewerAssets = () => requests.filter(path => /\b(?:StlViewer|stl\.worker)(?:[-.]|$)/.test(path));
  expect(viewerAssets()).toEqual([]);
  expect(requests).not.toContain(filePath);
  await open.click();
  const viewer = page.getByRole('region', { name: '3D preview of plate.STL' });
  // WebKit can run on a host without a WebGL context. Verify the fallback there.
  if (browserName === 'webkit') {
    await expect(viewer.getByText('Could not render STL. WebGL 2 may be unavailable.', { exact: false }).or(viewer.getByRole('button', { name: 'Reset view' }))).toBeVisible();
  } else {
    await expect(viewer.getByRole('button', { name: 'Reset view' })).toBeVisible();
    const model = viewer.getByLabel('STL model');
    await expect(model).toBeVisible();
    await page.getByRole('button', { name: 'Close 3D preview' }).focus();
    await page.keyboard.press('Tab');
    await expect(model).toBeFocused();
    await viewer.getByRole('button', { name: 'Reset view' }).click();
  }
  expect(viewerAssets().some(path => path.includes('StlViewer'))).toBe(true);
  expect(viewerAssets().some(path => path.includes('stl.worker'))).toBe(true);
  expect(requests.filter(path => path === filePath)).toHaveLength(1);
  await page.getByRole('button', { name: 'Close 3D preview' }).click();
  await expect(viewer).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Download plate.STL' })).toBeVisible();
});

test('retries artifact detail in place on the same owner at 320px', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 320, height: 844 });
  const requests: string[] = [];
  const ownerPath = '/api/remote-resources/build-box/api/artifacts/art-1';
  await page.route(ownerPath, (route) => {
    requests.push(new URL(route.request().url()).pathname);
    if (requests.length === 1) return route.fulfill({ status: 503, body: 'Owner temporarily unavailable' });
    return route.fulfill({ json: { ...artifact, items: [], remoteId: 'build-box' } });
  });
  await page.goto('/artifacts/art-1?remoteId=build-box');
  await expect(page.getByRole('alert')).toContainText('Owner temporarily unavailable');
  const document = await page.evaluateHandle(() => window.document);
  await page.getByRole('button', { name: 'Retry', exact: true }).click({ timeout: 5000 });
  await expect(page.getByRole('heading', { name: artifact.title })).toBeVisible();
  expect(await document.evaluate((previous) => previous === window.document)).toBe(true);
  expect(requests).toEqual([ownerPath, ownerPath]);
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect(page.getByRole('button', { name: /Delete|Share/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'Back to artifacts' }).click();
  await expect(page).toHaveURL(/\/artifacts\?remoteId=build-box$/);
});

test('browses, previews and confirms artifact deletion at 320px', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 320, height: 844 });
  let deleted = false;
  await page.route('/api/artifacts/stats', (route) => route.fulfill({ json: { count: 1, totalBytes: 11 } }));
  await page.route(/\/api\/artifacts(\?.*)?$/, (route) => route.fulfill({ json: { artifacts: deleted ? [] : [artifact], nextCursor: '' } }));
  await page.route('/api/artifacts/art-1', (route) => {
    if (route.request().method() === 'DELETE') { deleted = true; return route.fulfill({ status: 204 }); }
    return route.fulfill({ json: artifact });
  });
  await page.route('/api/artifacts/art-1/files/0', (route) => route.fulfill({ contentType: 'text/plain', body: 'build ok 42' }));

  await page.goto('/artifacts');
  await expect(page.getByTestId('artifact-stats')).toHaveText('1 artifacts · 11 B stored');
  await page.getByRole('link', { name: 'Build report' }).click();
  await expect(page.getByRole('heading', { name: 'Build report' })).toBeVisible();
  await expect(page.getByTestId('artifact-preview-text')).toHaveText('build ok 42');
  await expect(page.getByRole('link', { name: 'CI run' })).toHaveAttribute('href', 'https://ci.example/run/1');

  const remove = page.getByRole('button', { name: 'Delete', exact: true });
  await remove.click();
  const dialog = page.getByRole('dialog', { name: 'Delete "Build report"?' });
  const cancel = dialog.getByRole('button', { name: 'Cancel' });
  await expect(cancel).toBeFocused({ timeout: 5000 });
  await expect(dialog).toContainText('revokes any live share links');
  await cancel.press('Enter');
  await expect(dialog).toHaveCount(0);
  expect(deleted).toBe(false);
  await remove.click();
  await dialog.getByRole('button', { name: 'Delete artifact' }).click();
  await expect(page).toHaveURL(/\/artifacts$/);
  await expect(page.getByRole('heading', { name: 'No artifacts saved yet' })).toBeVisible();
});

for (const width of [1280, 390]) {
  test(`artifact sharing owns alerts and link controls at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 844 });
    const shared = { ...artifact, items: [...artifact.items, { kind: 'link', url: 'https://ci.example/releases/long-build-reference-with-deployment-notes-and-follow-up-checks', label: 'Deployment notes' }] };
    const old = { id: 'old', url: 'https://relay.example/v/old-report#key=example-only', createdAt: 1 };
    const created = { id: 'new', url: 'https://relay.example/v/new-report#key=example-only', createdAt: 2 };
    let attempts = 0;
    let revoked = false;
    await page.route('/api/artifacts/art-1', route => route.fulfill({ json: shared }));
    await page.route('/api/artifacts/art-1/files/0', route => route.fulfill({ contentType: 'text/plain', body: 'Build successful.' }));
    await page.route('/api/artifacts/art-1/shares', route => route.fulfill({ json: { relayConfigured: true, maxShareBytes: 32 * 1024 * 1024, shares: [old] } }));
    await page.route('/api/artifacts/art-1/share', route => {
      attempts++;
      if (attempts === 1) return route.fulfill({ status: 503, contentType: 'text/plain', body: 'Share relay temporarily unavailable.' });
      return route.fulfill({ json: created });
    });
    await page.route('/api/artifacts/art-1/share/old', route => { revoked = true; return route.fulfill({ status: 204 }); });
    await page.goto('/artifacts/art-1');
    await page.getByRole('button', { name: 'Share', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Share artifact', exact: true });
    await expect(dialog.getByRole('textbox', { name: 'Share link', exact: true })).toHaveValue(old.url);
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await dialog.getByRole('button', { name: 'Create share link', exact: true }).click();
    await expect(dialog.getByRole('alert')).toContainText('Share relay temporarily unavailable');
    await dialog.getByRole('button', { name: 'Create share link', exact: true }).click();
    await expect(dialog.getByRole('textbox', { name: 'Share link', exact: true })).toHaveCount(2);
    await expect(dialog.getByRole('textbox', { name: 'Share link', exact: true }).first()).toHaveValue(created.url);
    await expect(dialog.getByRole('alert')).toHaveCount(0);
    await dialog.getByRole('button', { name: 'Revoke', exact: true }).nth(1).click();
    await expect(dialog.getByRole('textbox', { name: 'Share link', exact: true })).toHaveCount(1);
    expect(revoked).toBe(true);
    await dialog.getByRole('button', { name: 'Close share dialog', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Share', exact: true })).toBeFocused();
  });

}
