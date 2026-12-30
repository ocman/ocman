import { readFile } from 'node:fs/promises';
import { test, expect, MOCK_SESSION } from './fixtures';

test('session file links open Explore on the session host', async ({ mockedPage: page, browserName }) => {
  const root = '/remote/worktree';
  const path = 'reports/Review notes.md';
  const session = { ...MOCK_SESSION, directory: `${root}/docs`, remoteId: 'remote-box' };
  await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), route => route.fulfill({ json: {
    session,
    messages: [{ id: 'a1', sessionId: session.id, timeCreated: 2000, data: { role: 'assistant', finish: 'stop' } }],
    parts: [{ id: 'p1', sessionId: session.id, messageId: 'a1', data: { type: 'text', text:
      `[Review notes](./reports/Review%20notes.md) [Other file](ocman://explore/file/docs/not-listed.md) [Absolute notes](file://${root}/reports/Review%20notes.md)`,
    } }],
    totalMessages: 1,
  } }));
  await page.route('/api/git/files?*', route => route.fulfill({ json: { root, files: [path] } }));
  const opened: string[] = [];
  await page.route('/api/git/file?*', route => {
    const params = new URL(route.request().url()).searchParams;
    expect(params.get('remoteId')).toBe(session.remoteId);
    expect(params.get('dir')).toBe(session.directory);
    expect(params.has('ignored')).toBe(false);
    opened.push(params.get('path') ?? '');
    return route.fulfill({ json: { path, content: '# Review results', size: 16, binary: false } });
  });

  let downloadAvailable = false;
  await page.route('/api/git/file/download?*', route => {
    const params = new URL(route.request().url()).searchParams;
    expect(params.get('remoteId')).toBe(session.remoteId);
    expect(params.get('dir')).toBe(session.directory);
    expect(params.get('path')).toBe(path);
    if (!downloadAvailable) return route.fulfill({ status: 503 });
    return route.fulfill({
      headers: {
        'Content-Disposition': 'attachment; filename="Review notes.md"',
        'Content-Security-Policy': "sandbox; default-src 'none'; frame-ancestors 'self'",
        'X-Frame-Options': 'SAMEORIGIN',
      },
      body: '# Review results',
    });
  });

  await page.goto(`/session/${session.id}`);
  const dialog = page.getByRole('dialog', { name: 'Explore', exact: true });
  await page.getByRole('link', { name: 'Review notes' }).click();
  expect(new URL(page.url()).searchParams.get('exploreFile')).toBe(path);
  await expect(dialog.getByRole('heading', { name: 'Review results' })).toBeVisible();
  await expect(dialog.getByRole('treeitem', { name: 'Review notes.md' })).toBeVisible();
  expect(opened).toEqual([path]);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole('link', { name: 'Other file' }).click();
  await expect(dialog.getByText('The linked file is not listed in this checkout.')).toBeVisible();
  expect(opened).toEqual([path]);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await page.getByRole('link', { name: 'Absolute notes' }).click();
  expect(new URL(page.url()).searchParams.get('exploreFile')).toBe(`${root}/${path}`);
  await expect(dialog.getByRole('heading', { name: 'Review results' })).toBeVisible();

  const sessionURL = page.url();
  await dialog.getByText('Download', { exact: true }).click();
  await expect(dialog.getByRole('alert')).toContainText('Download unavailable');
  expect(page.url()).toBe(sessionURL);

  downloadAvailable = true;
  // WebKit does not emit a download event for route-fulfilled iframe
  // attachments. In that engine verify the handoff to the browser.
  const downloadEvent = browserName === 'chromium' ? page.waitForEvent('download') : undefined;
  await dialog.getByRole('button', { name: 'Retry download' }).click();
  await expect(dialog.getByTitle('File download')).toHaveAttribute('src', /^\/api\/git\/file\/download\?/);
  if (downloadEvent) {
    const download = await downloadEvent;
    expect(download.suggestedFilename()).toBe('Review notes.md');
    expect(await readFile(await download.path(), 'utf8')).toBe('# Review results');
  }
  expect(page.url()).toBe(sessionURL);
  await expect(dialog.getByRole('alert')).toHaveCount(0);
  expect(opened).toEqual([path, path]);
});
