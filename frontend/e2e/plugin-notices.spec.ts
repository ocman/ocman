import { test, expect, MOCK_PROJECT, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

test('a plugin notice persists across pages, runs its declared action and clears with the snapshot', async ({ mockedPage: page }) => {
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  const pluginId = 'be.nousefreak.recorder';
  const recording = { id: 'recording-1', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', startedAt: Date.now() - 125_000,
    actions: [{ actionId: 'stop-recording', label: 'Stop recording', placement: 'global' }] };
  let snapshot: object = { [pluginId]: { pluginLabel: 'Meeting recorder', notices: [recording] } };
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: snapshot }));
  const invocations: { actionId: string; confirmationToken?: string }[] = [];
  await page.route('/api/plugins/actions/invoke', async (route) => {
    const request = route.request().postDataJSON() as { actionId: string; confirmationToken?: string };
    invocations.push(request);
    if (!request.confirmationToken) {
      await route.fulfill({ status: 409, json: { confirmation: { text: 'Stop the recording?', token: 'token-1', expiresAt: Date.now() + 60_000 } } });
      return;
    }
    snapshot = {};
    await route.fulfill({ json: { results: [{ kind: 'notice', text: 'Recording stopped.' }] } });
  });

  await page.goto('/sessions');
  const toast = page.getByRole('listitem').filter({ hasText: 'Recording meeting' });
  await expect(toast).toBeVisible();
  await expect(toast).toContainText('Meeting recorder');
  await expect(toast).toContainText('Audio is being captured.');
  await expect(toast).toContainText(/Elapsed 2m \d+s/);

  await page.goto('/projects');
  await expect(toast).toBeVisible();

  await toast.getByRole('button', { name: 'Stop recording' }).click();
  const dialog = page.getByRole('dialog', { name: 'Stop recording' });
  await expect(dialog).toContainText('Stop the recording?');
  await dialog.getByRole('button', { name: 'Confirm' }).click();
  await expect(dialog).toContainText('Recording stopped.');
  expect(invocations.map((i) => [i.actionId, i.confirmationToken])).toEqual([['stop-recording', undefined], ['stop-recording', 'token-1']]);
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(toast).toHaveCount(0);
});

test('a dismissed notice stays hidden until its ID changes', async ({ mockedPage: page }) => {
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  const notice = (id: string) => ({ 'org.example.notes': { pluginLabel: 'Notes', notices: [{ id, tone: 'info', title: 'Sync paused', actions: [] }] } });
  let snapshot: object = notice('sync-1');
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: snapshot }));

  await page.goto('/sessions');
  const toast = page.getByRole('listitem').filter({ hasText: 'Sync paused' });
  await toast.getByRole('button', { name: 'Dismiss Sync paused' }).click();
  await expect(toast).toHaveCount(0);
  // Survives the next poll and navigation while the ID is unchanged.
  await page.getByRole('link', { name: 'Projects' }).first().click();
  await page.waitForResponse('/api/plugins/notices?ownerId=local');
  await expect(toast).toHaveCount(0);
  snapshot = notice('sync-2');
  await expect(toast).toBeVisible();
});

test('a header pill stays visible and opens on a phone session page', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  const recording = { id: 'recording-2', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', placement: 'header',
    actions: [{ actionId: 'stop-recording', label: 'Stop recording', placement: 'global' }] };
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: { 'be.nousefreak.recorder': { pluginLabel: 'Meeting recorder', notices: [recording] } } }));

  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(),
    messages: [{ id: 'm1', sessionId: MOCK_SESSION.id, data: { role: 'assistant', finish: 'end_turn' }, timeCreated: 1 }],
    parts: [{ id: 'p1', messageId: 'm1', sessionId: MOCK_SESSION.id, data: { type: 'text', text: 'The login regression is fixed.' } }],
    totalMessages: 1,
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  // Phone session layout applies only once the conversation has loaded.
  await expect(page.getByText('The login regression is fixed.')).toBeVisible();
  const pill = page.getByRole('button', { name: 'Recording meeting' });
  await expect(pill).toBeVisible();
  await pill.click();
  const popover = page.getByRole('dialog', { name: 'Recording meeting details' });
  await expect(popover).toContainText('Audio is being captured.');
  await expect(popover.getByRole('button', { name: 'Stop recording' })).toBeVisible();
});

async function openPhoneSession(page: import('@playwright/test').Page, notices: object[]) {
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: { 'be.nousefreak.recorder': { pluginLabel: 'Meeting recorder', notices } } }));
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(),
    messages: [{ id: 'm1', sessionId: MOCK_SESSION.id, data: { role: 'assistant', finish: 'end_turn' }, timeCreated: 1 }],
    parts: [{ id: 'p1', messageId: 'm1', sessionId: MOCK_SESSION.id, data: { type: 'text', text: 'The login regression is fixed.' } }],
    totalMessages: 1,
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  // The phone session layout applies only once the conversation has loaded.
  await expect(page.getByText('The login regression is fixed.')).toBeVisible();
}

test('header pills fit a 320px phone session beside the header actions and stay tappable', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  const notice = (id: string, title: string) => ({ id, tone: 'warning', title, placement: 'header', actions: [] });
  await openPhoneSession(page, [
    notice('long-1', 'Recording a very long client review meeting'),
    notice('long-2', 'Automatic capture of a second long meeting title'),
    notice('long-3', 'Third long notice title for the overflow check'),
  ]);
  const pills = page.locator('.header-plugin-pills button');
  await expect(pills).toHaveCount(3);
  const details = await page.getByTestId('mobile-details-toggle').boundingBox();
  const strip = await page.locator('.header-plugin-pills').boundingBox();
  expect(details).not.toBeNull();
  expect(strip).not.toBeNull();
  // The strip scrolls within its own bounds, so it never covers the details toggle or leaves the screen.
  expect(strip!.x).toBeGreaterThanOrEqual(0);
  expect(strip!.x + strip!.width).toBeLessThanOrEqual(details!.x);
  await expect(page.getByTestId('mobile-details-toggle')).toBeInViewport();
  // The last notice is reached by scrolling the strip, then opens its details.
  await pills.nth(2).click();
  await expect(page.getByRole('dialog', { name: 'Third long notice title for the overflow check details' })).toBeVisible();
});

test('header pills stay visible and open while the phone session list is open', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openPhoneSession(page, [{ id: 'recording-3', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', placement: 'header', actions: [] }]);
  // On phones the session list opens from the details panel.
  await page.getByTestId('mobile-details-toggle').click();
  await page.getByTestId('mobile-sessions-toggle').click();
  await expect(page.locator('.session-layout.mobile-sidebar-open')).toBeVisible();
  const pill = page.getByRole('button', { name: 'Recording meeting' });
  await expect(pill).toBeVisible();
  await pill.click();
  await expect(page.getByRole('dialog', { name: 'Recording meeting details' })).toContainText('Audio is being captured.');
});

test('header pills leave Project quick settings tappable on a crowded 320px project page', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  await page.route('/api/doctor', (route) => route.fulfill({ json: { checks: [{ id: 'optional-check', ok: false, required: false, title: 'Optional check', detail: 'Not configured' }] } }));
  await page.route('/api/projects', (route) => route.fulfill({ json: [{ ...MOCK_PROJECT, remoteId: 'B', remoteName: 'Build machine with a very long name' }] }));
  const notice = (id: string, title: string) => ({ id, tone: 'warning', title, placement: 'header', actions: [] });
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: { 'be.nousefreak.recorder': { pluginLabel: 'Meeting recorder', notices: [
    notice('long-1', 'Recording a very long client review meeting'),
    notice('long-2', 'Automatic capture of a second long meeting title'),
    notice('long-3', 'Third long notice title for the overflow check'),
  ] } } }));

  await page.goto(`/project/${encodeURIComponent(MOCK_PROJECT.directory)}?remoteId=B`);
  await expect(page.locator('.header-plugin-pills button')).toHaveCount(3);
  await expect(page.getByTestId('setup-status-trigger')).toBeVisible();
  const quick = page.getByRole('button', { name: 'Project quick settings' });
  const box = await quick.boundingBox();
  const title = await page.locator('.app-header h1').boundingBox();
  expect(box).not.toBeNull();
  expect(title).not.toBeNull();
  // The heading clips its contents, so measure the part of the trigger that is actually visible.
  const visible = Math.min(box!.x + box!.width, title!.x + title!.width) - Math.max(box!.x, title!.x);
  expect(visible).toBeGreaterThanOrEqual(44);
  await quick.click({ position: { x: 10, y: box!.height / 2 } });
  await expect(page.getByRole('dialog', { name: 'Project quick settings' })).toBeVisible();
  await page.keyboard.press('Escape');
  // The notices still open from their narrower strip.
  await page.screenshot({ path: test.info().outputPath('crowded-project-header.png') });
  await page.locator('.header-plugin-pills button').first().click();
  await expect(page.getByRole('dialog', { name: 'Recording a very long client review meeting details' })).toBeVisible();
});

test('a header pill opens while hovered and stays open after a click', async ({ mockedPage: page }) => {
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  const recording = { id: 'recording-3', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', placement: 'header', actions: [] };
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: { 'be.nousefreak.recorder': { pluginLabel: 'Meeting recorder', notices: [recording] } } }));
  await page.goto('/sessions');
  const pill = page.getByRole('button', { name: 'Recording meeting' });
  const popover = page.getByRole('dialog', { name: 'Recording meeting details' });
  await pill.hover();
  await expect(popover).toContainText('Audio is being captured.');
  await popover.hover();
  await page.mouse.move(5, 600);
  await expect(popover).toBeHidden();
  await pill.hover();
  await expect(popover).toBeVisible();
  await pill.click();
  await expect(popover).toBeFocused();
  await page.mouse.move(5, 600);
  await expect(popover).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(popover).toBeHidden();
});

test('a header pill shows the turning logo ring only while its plugin uses the microphone', async ({ mockedPage: page }) => {
  const owner = { remoteId: 'local', pluginManagement: true, capabilities: {} };
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [owner], platforms: [] } }));
  let microphone = true;
  await page.route('/api/plugins/notices?ownerId=local', (route) => route.fulfill({ json: { 'be.nousefreak.hands-free': { pluginLabel: 'Hands-free',
    notices: [{ id: 'voice', tone: 'info', title: 'Assistant', placement: 'header', actions: [], ...(microphone && { microphone }) }] } } }));
  await page.goto('/sessions');
  const pill = page.locator('.header-plugin-pills button');
  await expect(pill).toHaveAccessibleName(/Assistant.*microphone in use/);
  const angle = () => pill.evaluate((el) => getComputedStyle(el).getPropertyValue('--pill-ring-angle'));
  await expect(pill).toHaveCSS('background-image', /conic-gradient/);
  const start = await angle();
  await expect.poll(angle).not.toBe(start);
  await page.locator('.app-header').screenshot({ path: test.info().outputPath('listening.png') });
  // The hover style of ghost buttons must not replace the ring.
  await pill.hover();
  await expect(pill).toHaveCSS('background-image', /conic-gradient/);
  const inUse = page.getByRole('dialog', { name: 'Assistant details' }).getByText('Microphone in use');
  await expect(inUse).toBeVisible();
  await page.screenshot({ path: test.info().outputPath('popover.png'), clip: { x: 880, y: 0, width: 400, height: 160 } });
  await page.mouse.move(5, 600);
  await expect(inUse).toBeHidden();
  // The keyboard reaches the same text.
  await pill.press('Enter');
  await expect(inUse).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(inUse).toBeHidden();
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await expect(pill).toHaveCSS('animation-name', 'none');
  await expect(pill).toHaveCSS('background-image', /conic-gradient/);
  await expect(pill.getByTestId('microphone-dot')).toBeInViewport({ ratio: 1 });
  await page.mouse.move(5, 600);
  // The dot still fits a phone's narrower button.
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(pill.getByTestId('microphone-dot')).toBeInViewport({ ratio: 1 });
  await page.locator('.app-header').screenshot({ path: test.info().outputPath('phone.png') });
  microphone = false;
  await expect(pill).toHaveCSS('background-image', 'none');
  await expect(pill).toHaveAccessibleName('Assistant');
  await expect(pill.getByTestId('microphone-dot')).toHaveCount(0);
  await page.locator('.app-header').screenshot({ path: test.info().outputPath('idle.png') });
});
