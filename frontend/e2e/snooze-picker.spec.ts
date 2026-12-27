import { test, expect, MOCK_SESSION } from './fixtures';

for (const width of [320, 390, 1280]) {
  test(`snooze choices persist and custom picker fits at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/settings?tab=sessions');
    const minutes = page.getByRole('spinbutton', { name: 'Quick choice 1 minutes' });
    await minutes.fill('15');
    await minutes.press('Enter');
    await expect(minutes).toHaveValue('15');
    await page.reload();
    await expect(page.getByRole('spinbutton', { name: 'Quick choice 1 minutes' })).toHaveValue('15');
    await page.goto(width <= 640 ? '/sessions' : `/session/${MOCK_SESSION.id}`);
    const row = width <= 640
      ? page.getByRole('row').filter({ has: page.getByRole('link', { name: /Refactor auth module/ }) })
      : page.getByTestId('session-sidebar').getByRole('button', { name: /Refactor auth module/ });
    await row.hover();
    await row.getByRole('button', { name: 'Snooze conversation' }).click();
    await expect(page.getByRole('menuitem', { name: 'In 15 mins', exact: true })).toBeVisible();
    await expect(page.getByRole('menuitem', { name: 'Tomorrow at 8:00 AM', exact: true })).toBeVisible();
    await page.getByRole('menuitem', { name: 'Custom...', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Snooze conversation' });
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole('button', { name: 'Snooze', exact: true })).toBeEnabled();
    await dialog.getByLabel('Wake-up date').fill('2099-01-02');
    await dialog.getByLabel('Wake-up time').fill('14:30');
    await expect(dialog.getByRole('status')).toContainText('Wakes');
    const box = await dialog.boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(width);
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await testInfo.attach(`snooze-${width}`, { body: await page.screenshot(), contentType: 'image/png' });
    const request = page.waitForRequest('**/api/session/snooze');
    await page.route('/api/session/snooze', route => route.fulfill({ json: { ok: true } }));
    await dialog.getByRole('button', { name: 'Snooze', exact: true }).click();
    expect((await request).postDataJSON().until).toBe(await page.evaluate(() => new Date('2099-01-02T14:30').getTime()));
    await expect(dialog).toBeHidden();
  });
}

for (const { timezoneId, now, date, time, until } of [
  { timezoneId: 'America/New_York', now: '2026-11-01T02:10:00Z', date: '2026-11-01', time: '01:00', until: '2026-11-01T06:00:00Z' },
  { timezoneId: 'Australia/Lord_Howe', now: '2026-10-03T11:20:00Z', date: '2026-10-04', time: '03:00', until: '2026-10-03T16:00:00Z' },
]) {
  test.describe(timezoneId, () => {
    test.use({ timezoneId, viewport: { width: 390, height: 844 } });

    test('confirms the nearest real local hour across a clock change', async ({ mockedPage: page }) => {
      await page.goto('/sessions');
      const row = page.getByRole('row').filter({ has: page.getByRole('link', { name: /Refactor auth module/ }) });
      await row.hover();
      await row.getByRole('button', { name: 'Snooze conversation' }).click();
      await page.clock.setFixedTime(new Date(now));
      await page.getByRole('menuitem', { name: 'Custom...', exact: true }).click();
      const dialog = page.getByRole('dialog', { name: 'Snooze conversation' });
      await expect(dialog.getByLabel('Wake-up date')).toHaveValue(date);
      await expect(dialog.getByLabel('Wake-up time')).toHaveValue(time);
      await page.route('/api/session/snooze', route => route.fulfill({ json: { ok: true } }));
      const request = page.waitForRequest('**/api/session/snooze');
      await dialog.getByRole('button', { name: 'Snooze', exact: true }).click();
      expect((await request).postDataJSON().until).toBe(Date.parse(until));
    });
  });
}
