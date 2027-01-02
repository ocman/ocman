import { test, expect } from './fixtures';

test.describe('Inbox at phone width', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  const messages = [
    { id: 'build', remoteId: 'local', title: 'Build finished', body: 'Ready for review.', createdAt: 2, readAt: 2, category: 'general' },
    { id: 'routine', remoteId: 'local', title: 'Routine finished', body: 'Scheduled report.', createdAt: 1, readAt: 1, category: 'routine' },
  ];

  test.beforeEach(async ({ mockedPage: page }) => {
    await page.route('**/api/inbox**', (route) => route.fulfill({ json: { items: messages, unreadTotal: 0 } }));
  });

  test('replaces Inbox search in the URL and restores it on reload', async ({ mockedPage: page }) => {
    await page.goto('/inbox?status=all&owner=laptop&tag=a&tag=b');
    await expect(page.getByRole('button', { name: /Routine finished/ })).toBeVisible();
    const historyLength = await page.evaluate(() => history.length);
    const search = page.getByRole('searchbox', { name: 'Search inbox' });
    await search.pressSequentially('Build');
    await expect(page.getByRole('button', { name: /Routine finished/ })).toHaveCount(0);
    await expect(page).toHaveURL('/inbox?status=all&owner=laptop&tag=a&tag=b&q=Build');
    expect(await page.evaluate(() => history.length)).toBe(historyLength);
    await page.reload();
    await expect(search).toHaveValue('Build');
    await expect(page.getByRole('button', { name: /Build finished/ })).toBeVisible();
    await expect(page.getByRole('button', { name: /Routine finished/ })).toHaveCount(0);
    await search.fill('');
    await expect(page).toHaveURL('/inbox?status=all&owner=laptop&tag=a&tag=b');
    await expect(page.getByRole('button', { name: /Routine finished/ })).toBeVisible();
  });

  test('clears Inbox filters from a successful no-results state', async ({ mockedPage: page }) => {
    await page.goto('/inbox?owner=laptop&status=unread&category=general&q=Build');
    await expect(page.getByText('No messages match these filters.')).toBeVisible();
    await page.getByRole('button', { name: 'Clear filters' }).click();
    await expect(page).toHaveURL('/inbox?owner=laptop');
    await expect(page.getByRole('searchbox', { name: 'Search inbox' })).toHaveValue('');
    await expect(page.getByRole('button', { name: /Routine finished/ })).toBeVisible();
  });

  test('returning from a message reuses the Inbox list history entry', async ({ mockedPage: page }) => {
    await page.goto('/sessions');
    await page.getByRole('navigation', { name: 'Phone navigation' }).getByRole('link', { name: 'Inbox' }).click();
    await page.getByRole('radio', { name: 'Primary' }).click();
    await page.getByRole('button', { name: /Build finished/ }).click();
    await expect(page.getByRole('heading', { name: 'Build finished' })).toBeVisible();
    await page.getByRole('button', { name: 'Back to messages' }).click();
    await expect(page).toHaveURL('/inbox?category=general');
    await expect(page.getByRole('radio', { name: 'Primary' })).toBeChecked();
    await page.goBack();
    await expect(page).toHaveURL('/sessions');
  });

  test('a direct link replaces the reader with the filtered Inbox list', async ({ mockedPage: page }) => {
    await page.goto('/inbox?category=general&q=Build&item=local%3Abuild');
    await expect(page.getByRole('heading', { name: 'Build finished' })).toBeVisible();
    const historyLength = await page.evaluate(() => history.length);
    await page.getByRole('button', { name: 'Back to messages' }).click();
    await expect(page).toHaveURL('/inbox?category=general&q=Build');
    expect(await page.evaluate(() => history.length)).toBe(historyLength);
    await expect(page.getByRole('searchbox', { name: 'Search inbox' })).toHaveValue('Build');
  });

  test('Escape returns focus to Inbox actions without changing blur or click dismissal', async ({ mockedPage: page }) => {
    await page.goto('/inbox');
    const trigger = page.getByLabel('Inbox actions');
    const action = page.getByRole('button', { name: 'Archive all read' });
    const search = page.getByRole('searchbox', { name: 'Search inbox' });
    await trigger.focus();
    await trigger.press('Enter');
    await action.focus();
    await expect(action).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(action).toBeHidden();
    await expect(trigger).toBeFocused();

    await trigger.press('Enter');
    await action.focus();
    await search.focus();
    await expect(action).toBeHidden();
    await expect(search).toBeFocused();

    await trigger.click();
    await action.focus();
    await search.click();
    await expect(action).toBeHidden();
    await expect(search).toBeFocused();
  });
});

test('a report table keeps its header words whole and its cells framed', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1180, height: 820 });
  const prose = 'Check the workflow handles the existing release before retrying the publish step. '.repeat(3);
  const body = `| Rank | What to do | Why it matters |\n| ---: | --- | --- |\n| 1 | ${prose} | ${prose} |`;
  await page.route('**/api/inbox**', (route) => route.fulfill({ json: {
    items: [{ id: 'report', remoteId: 'local', title: 'Maintenance report', body, createdAt: 1, readAt: 1, category: 'routine' }], unreadTotal: 0,
  } }));
  await page.goto('/inbox?item=local%3Areport');
  const header = page.getByRole('columnheader', { name: 'Rank' });
  await expect(header).toBeVisible();
  const lines = await header.evaluate((cell) => {
    const range = document.createRange();
    range.selectNodeContents(cell);
    return range.getClientRects().length;
  });
  expect(lines).toBe(1);
  await expect(header).toHaveCSS('border-top-width', '1px');
  await expect(header).toHaveCSS('padding-left', '8px');
});

test('code copying reports denial and succeeds on retry', async ({ mockedPage: page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: {
      writeText: async () => { throw new Error('Clipboard denied'); },
    } });
    document.execCommand = () => false;
  });
  await page.route('**/api/inbox**', (route) => route.fulfill({ json: {
    items: [{ id: 'code', remoteId: 'local', title: 'Copy example', body: '```ts\nconst answer = 42;\n```', createdAt: 1, readAt: 1 }], unreadTotal: 0,
  } }));
  await page.goto('/inbox');
  const copy = page.getByRole('button', { name: 'Copy code' });
  await copy.focus();
  await copy.press('Enter');
  await expect(page.getByRole('status')).toHaveText('Could not copy to clipboard. Try again.');
  await page.evaluate(() => {
    navigator.clipboard.writeText = async (text: string) => {
      (window as Window & { copiedText?: string }).copiedText = text;
    };
  });
  await copy.click();
  await expect(page.getByRole('status')).toHaveText('Copied!');
  expect(await page.evaluate(() => (window as Window & { copiedText?: string }).copiedText)).toBe('const answer = 42;\n');
});

test('an expanded diagram is centered in a full-screen viewer', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1180, height: 820 });
  await page.route('**/api/inbox**', (route) => route.fulfill({ json: {
    items: [{ id: 'flow', remoteId: 'local', title: 'Release flow', body: '```mermaid\nflowchart LR\n  Build --> Publish\n```', createdAt: 1, readAt: 1 }], unreadTotal: 0,
  } }));
  await page.goto('/inbox?item=local%3Aflow');
  await page.getByRole('button', { name: 'Expand Mermaid diagram' }).click();
  const dialog = page.getByRole('dialog', { name: 'Mermaid diagram' });
  await expect(dialog).toBeVisible();
  await expect.poll(() => dialog.boundingBox()).toEqual({ x: 12, y: 12, width: 1156, height: 796 });
  await expect.poll(async () => {
    const svg = await dialog.locator('svg').boundingBox();
    return svg && Math.round(svg.x + svg.width / 2);
  }).toBe(590);
});

test.describe('Inbox on a touch device', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 1180, height: 820 } });

  test('shows Copy code without hovering', async ({ mockedPage: page }) => {
    await page.route('**/api/inbox**', (route) => route.fulfill({ json: {
      items: [{ id: 'code', remoteId: 'local', title: 'Copy example', body: '```ts\nconst answer = 42;\n```', createdAt: 1, readAt: 1 }], unreadTotal: 0,
    } }));
    await page.goto('/inbox?item=local%3Acode');
    await expect(page.getByRole('button', { name: 'Copy code' })).toHaveCSS('opacity', '1');
  });
});

test('mark unread updates navigation and survives reloading the inbox', async ({ mockedPage: page }) => {
  let readAt: number | undefined = Date.now();
  await page.route('**/api/inbox**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/api/inbox/unread') {
      expect(route.request().postDataJSON()).toEqual({ id: 'message-1', remoteId: 'local' });
      readAt = undefined;
      await route.fulfill({ status: 204 });
    } else if (path === '/api/inbox/open') {
      readAt = Date.now();
      await route.fulfill({ status: 204 });
    } else {
      await route.fulfill({ json: { items: [{ id: 'message-1', remoteId: 'local', title: 'Review ready', body: 'Please review the changes.', createdAt: 1, readAt }], unreadTotal: readAt ? 0 : 1 } });
    }
  });
  await page.goto('/inbox');
  await page.getByRole('button', { name: /Review ready/ }).click();
  await page.getByRole('button', { name: 'Mark unread' }).click();
  await expect(page.getByRole('heading', { name: 'Select a message' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Inbox, 1 unread messages' })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('radio', { name: 'Unread', exact: true })).toBeVisible();
  await page.getByRole('button', { name: /Review ready/ }).click();
  await expect(page.getByRole('radio', { name: 'Unread', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Inbox', exact: true })).toBeVisible();
});

for (const reply of ['once', 'always', 'reject'] as const) {
  test(`permission inbox supports ${reply} and archives the resolved request`, async ({ mockedPage: page }) => {
    let resolved = false;
    let received: unknown;
    const permission = { platform: 'r-laptop:opencode', sessionId: 'child-session', permissionId: 'perm-1', permission: 'bash', patterns: ['git status'], always: ['git *'], metadata: { command: 'git status' } };
    await page.route('**/api/inbox', (route) => route.fulfill({ json: {
      items: [
        ...(!resolved ? [{ id: 'permission', remoteId: 'laptop', category: 'permission', title: 'Deployment review: Permission requested: bash', body: 'Review this request.', permission, session: { platform: permission.platform, sessionId: permission.sessionId, title: 'Deployment review' }, createdAt: 2, readAt: 1 }] : []),
        { id: 'factory', remoteId: 'local', category: 'factory', title: 'Factory delivered', body: 'Ready for review.', createdAt: 1, readAt: 1 },
      ], unreadTotal: 0,
    } }));
    await page.route('**/api/session/child-session/permissions/perm-1?*', (route) => {
      expect(new URL(route.request().url()).searchParams.get('platform')).toBe('r-laptop:opencode');
      received = route.request().postDataJSON();
      resolved = true;
      return route.fulfill({ status: 204 });
    });
    await page.goto('/inbox?category=permission');
    await expect(page.getByRole('combobox')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Factory delivered/ })).toHaveCount(0);
    await page.getByRole('radio', { name: 'Factory', exact: true }).click();
    await expect(page.getByRole('radio', { name: 'Factory', exact: true })).toBeChecked();
    await expect(page.getByRole('button', { name: /Factory delivered/ })).toBeVisible();
    await expect(page.getByRole('button', { name: /Permission requested: bash/ })).toHaveCount(0);
    const types = page.getByRole('radiogroup', { name: 'Message type' });
    await expect(types.getByRole('radio', { checked: true })).toHaveCount(1);
    await expect(types.getByText('Factory', { exact: true })).toBeVisible();
    await expect(types.getByText('Permissions', { exact: true })).toHaveCount(0);
    await types.getByRole('radio', { name: 'All', exact: true }).click();
    await expect(types.getByRole('radio', { name: 'All', exact: true })).toBeChecked();
    await page.getByRole('button', { name: /Permission requested: bash/ }).click();
    if (reply === 'reject') await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByRole('region', { name: 'Permission actions' })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Deployment review: Permission requested: bash' })).toBeVisible();
    await expect(page.getByTestId('inbox-message-header').getByRole('link', { name: 'Deployment review' })).toHaveAttribute('href', '/session/child-session?platform=r-laptop%3Aopencode');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.waitForTimeout(400); // Existing permission controls reject in-flight keys for 350 ms.
    await page.getByRole('button', { name: { once: 'Allow once', always: 'Allow always', reject: 'Reject' }[reply], exact: true }).click();
    if (reply === 'always') {
      expect(received).toBeUndefined();
      await expect(page.getByText('git *', { exact: false })).toBeVisible();
      await page.getByRole('button', { name: 'Confirm', exact: true }).click();
    }
    await expect(page.getByRole('button', { name: /Permission requested: bash/ })).toHaveCount(0);
    await expect(page.getByRole('button', { name: /Factory delivered/ })).toBeVisible();
    expect(received).toEqual({ reply });
  });
}
