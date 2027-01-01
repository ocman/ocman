import { test, expect, MOCK_SESSION, makeCapabilitiesWithPort, mockSessionWithLiveConnection } from './fixtures';
import type { Page } from '@playwright/test';
import { mockDraftRoutes } from './draft-routes';

const LONG_MODEL = 'google/gemini-4-neon-medium-preview-extended';

async function openSession(page: Page, { status = 'busy', mode = [] as object[] } = {}) {
  const caps = makeCapabilitiesWithPort();
  await page.route('**/api/capabilities', route => route.fulfill({ json: { ...caps,
    platforms: caps.platforms.map(platform => ({ ...platform, capabilities: { ...platform.capabilities, permissionRules: true, autoApprove: true } })),
  } }));
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
    session: { ...mockSessionWithLiveConnection(), status, contextTokenCount: 149_700, activeDurationMs: 185_000, totalEstCost: 1.22 },
    messages: [], parts: [], totalMessages: 0, defaultAgent: 'build', defaultModel: LONG_MODEL,
  } }));
  await page.route(`**/api/session/${MOCK_SESSION.id}/models*`, route => route.fulfill({ json: [
    { provider: 'google', model: 'gemini-4-neon-medium-preview-extended', name: 'Gemini 4 Neon Medium Preview Extended', variants: ['low', 'high'] },
  ] }));
  await page.route(`**/api/session/${MOCK_SESSION.id}/permission-rules`, route => route.fulfill({ json: { rules: mode } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  await expect(page.getByRole('textbox', { name: 'Message' })).toBeEnabled();
}

/** Controls in the toolbar and footer stay on screen and never cover each other. */
async function expectNoOverlap(page: Page) {
  const problems = await page.getByTestId('conversation-composer').evaluate((composer) => {
    const boxes = [...composer.querySelectorAll('.oc-composer-bar button, .oc-composer-footer button, .oc-composer-footer .oc-bar-dots')]
      .map(element => ({ name: element.getAttribute('aria-label') || element.textContent || element.className, box: element.getBoundingClientRect() }))
      .filter(({ box }) => box.width > 0);
    const found = boxes.filter(({ box }) => box.left < 0 || box.right > innerWidth).map(({ name }) => `${name} is off screen`);
    boxes.forEach((a, i) => boxes.slice(i + 1).forEach((b) => {
      const width = Math.min(a.box.right, b.box.right) - Math.max(a.box.left, b.box.left);
      const height = Math.min(a.box.bottom, b.box.bottom) - Math.max(a.box.top, b.box.top);
      if (width > 1 && height > 1) found.push(`${a.name} overlaps ${b.name}`);
    }));
    return found;
  });
  expect(problems).toEqual([]);
}

for (const width of [320, 360, 412]) {
  test(`composer controls fit a ${width}px phone, running and while typing`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openSession(page, { mode: [{ permission: '*', pattern: '*', action: 'allow' }] });
    await expect(page.getByRole('button', { name: 'Permission mode: YOLO' })).toBeVisible();
    await expect(page.getByRole('button', { name: /^Stop generation/ })).toHaveCount(1);
    await expectNoOverlap(page);
    await page.getByRole('textbox', { name: 'Message' }).fill('Also cover this');
    await expect(page.getByRole('button', { name: 'Queue for next idle' })).toBeVisible();
    // Send replaced the toolbar's stop button, so the footer offers it.
    await expect(page.getByRole('button', { name: /^Stop generation/ })).toHaveCount(1);
    await expectNoOverlap(page);
  });
}

test('the phone settings sheet reaches every setting', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 412, height: 844 });
  await openSession(page);
  const summary = page.getByRole('button', { name: /^Session settings/ });
  const sheet = page.getByRole('dialog', { name: 'Session settings' });
  await expect(page.getByRole('button', { name: /^Permission mode/ })).toHaveCount(0);

  await summary.click();
  let saved: unknown;
  await page.route(`**/api/session/${MOCK_SESSION.id}/auto-approve`, route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { enabled: !!saved, overridden: !!saved } });
    saved = route.request().postDataJSON();
    return route.fulfill({ status: 204 });
  });
  const autoApprove = sheet.getByRole('checkbox', { name: 'Auto-approve' });
  await expect(sheet.getByText('An AI reviewer approves safe requests for you')).toBeVisible();
  // The mocked event stream keeps reconnecting. Each reconnect rereads the setting and
  // briefly disables the switch, which can swallow a click.
  await expect(async () => {
    if (!await autoApprove.isChecked()) await autoApprove.click();
    await expect(autoApprove).toBeChecked({ timeout: 1_000 });
  }).toPass();
  expect(saved).toMatchObject({ enabled: true });

  await sheet.getByRole('button', { name: 'Permission mode: Default' }).click();
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole('dialog', { name: 'Permission mode...' })).toBeVisible();
  await page.keyboard.press('Escape');

  await summary.click();
  await sheet.getByRole('button', { name: /^Model:/ }).click();
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(1);
});

test('Escape closes the settings sheet without stopping the turn', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 412, height: 844 });
  let aborted = false;
  await page.route('**/abort*', route => { aborted = true; return route.fulfill({ json: {} }); });
  await openSession(page);
  const summary = page.getByRole('button', { name: /^Session settings/ });
  await summary.click();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(summary).toBeFocused();
  expect(aborted).toBe(false);
});

for (const [device, viewport] of Object.entries({ 'iPad portrait': { width: 768, height: 1024 }, desktop: { width: 1280, height: 900 } })) {
  test(`${device} keeps the inline composer controls`, async ({ mockedPage: page }) => {
    await page.setViewportSize(viewport);
    await openSession(page);
    await expect(page.getByRole('button', { name: /^Session settings/ })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Permission mode: Default' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Auto-approve' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Stop generation (Esc twice)' })).toBeVisible();
    await expect(page.getByRole('textbox', { name: 'Message' })).not.toHaveAttribute('placeholder', 'Message');
  });
}

test('a new conversation shows its machine and checkout below the message', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 360, height: 844 });
  const source = mockSessionWithLiveConnection();
  const local = { remoteId: 'local', remoteName: 'This machine', platform: source.platform, dir: source.directory };
  const box = { remoteId: 'box', remoteName: 'Build box', platform: 'r-box:opencode', dir: '/different/checkout' };
  const caps = makeCapabilitiesWithPort();
  await page.route('**/api/capabilities', route => route.fulfill({ json: { ...caps,
    platforms: caps.platforms.map(platform => ({ ...platform, capabilities: { ...platform.capabilities, permissionRules: true } })),
  } }));
  await page.route('**/api/sessions/resolve-targets', route => route.fulfill({ json: { candidates: [local, box], remotes: [box] } }));
  await page.route('**/api/sessions/prepare', route => route.fulfill({ json: {
    platform: source.platform, defaultAgent: 'build', agents: [{ name: 'build' }], commands: [], models: { hasProviders: true, models: [] }, liveConnection: true,
  } }));
  await page.route('**/api/git/info*', route => route.fulfill({ json: {} }));
  await page.route('**/api/worktree/list*', route => route.fulfill({ json: { worktrees: [] } }));
  await mockDraftRoutes(page, () => ({}));
  await page.goto(`/session/new?dir=${encodeURIComponent(source.directory)}&platform=${encodeURIComponent(source.platform)}`);
  const summary = page.getByRole('button', { name: /^Session settings/ });
  await expect(summary).toBeVisible();
  const message = (await page.getByRole('textbox', { name: 'Message' }).boundingBox())!;
  for (const name of ['Session machine', 'Session target']) {
    const control = page.getByRole('combobox', { name });
    await expect(control).toBeVisible();
    expect((await control.boundingBox())!.y).toBeGreaterThan(message.y + message.height);
  }
  await expectNoOverlap(page);
  await summary.click();
  await page.getByRole('button', { name: 'Permission mode: Default' }).click();
  await page.getByRole('option', { name: /Plan only/ }).click();
  await expect(page.getByRole('button', { name: 'Permission mode: Plan only' })).toBeVisible();
});
