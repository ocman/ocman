import { test, expect } from './fixtures';

test('subscription and cost periods stay independent across tabs and reload', async ({ mockedPage: page }) => {
  const now = Date.now();
  await page.route('**/api/provider-usage/history?*', route => route.fulfill({ json: {
    sampleIntervalMs: 300000,
    samples: [0, 1, 2].map(index => ({ sampledAt: now - (2 - index) * 300000, provider: {
      id: 'codex', name: 'Codex', plan: 'pro', status: 'ok', windows: [{ name: '5 hours', usedPercent: 20 + index * 10, resetsAt: new Date(now + 3600000).toISOString() }],
    } })),
  } }));
  await page.goto('/analytics/models?days=90');
  const costPeriod = page.getByRole('combobox', { name: 'Last', exact: true });
  await expect(costPeriod).toHaveText('90 days');
  await expect(page.getByRole('heading', { name: 'Subscription burndown', exact: true })).not.toBeVisible();
  await page.getByRole('link', { name: 'Subscription', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Subscription burndown', exact: true })).toBeVisible();
  await expect(page.getByRole('img', { name: 'Codex subscription usage history' })).toBeVisible();
  await page.getByRole('combobox', { name: 'History period' }).selectOption('30');
  await page.reload();
  await expect(page.getByRole('combobox', { name: 'History period' })).toHaveValue('30');
  await expect(page.getByRole('img', { name: 'Codex subscription usage history' })).toBeVisible();
  await page.getByRole('link', { name: 'Cost & models', exact: true }).click();
  await expect(costPeriod).toHaveText('90 days');
  await expect(page.getByRole('heading', { name: 'Subscription burndown', exact: true })).not.toBeVisible();
  await costPeriod.click();
  await page.getByRole('option', { name: '7 days', exact: true }).click();
  await page.getByRole('link', { name: 'Subscription', exact: true }).click();
  await expect(page.getByRole('combobox', { name: 'History period' })).toHaveValue('30');
});

test('provider usage history exposes chart readings by keyboard', async ({ mockedPage: page }) => {
  const now = Date.now();
  const interval = 300_000;
  const readings = [20, 30, null, 42];
  const timestamps = readings.map((_, index) => now - (3 - index) * interval);
  await page.route('**/api/provider-usage/history?*', route => route.fulfill({ json: {
    sampleIntervalMs: interval,
    samples: readings.map((value, index) => ({ sampledAt: timestamps[index], provider: {
      id: 'codex', name: 'Codex', status: value === null ? 'upstream_error' : 'ok',
      windows: value === null ? [] : [{ name: '5 hours', usedPercent: value }],
    } })),
  } }));
  await page.goto('/analytics/subscription');
  const card = page.getByRole('region', { name: 'Codex' });
  await expect(card.getByRole('img', { name: 'Codex subscription usage history' })).toBeVisible();
  const toggle = card.getByRole('button', { name: 'View chart data' });
  const table = card.getByRole('table', { name: 'Codex subscription usage history data' });
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(table).toHaveCount(0);
  const refresh = page.getByTestId('page-content').getByRole('button', { name: 'Refresh', exact: true });
  await expect(refresh).toBeEnabled();
  await refresh.focus();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('tab', { name: 'Burndown' })).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('radio', { name: 'Average pace' })).toBeFocused();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('radio', { name: 'Recent pace' })).toBeChecked();
  await page.keyboard.press('Tab');
  await expect(toggle).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
  await expect(table.getByRole('columnheader')).toHaveText(['Timestamp', 'Quota window or budget', 'Used']);
  const rows = table.getByRole('row');
  for (const [index, value] of [...readings].reverse().entries()) {
    const row = rows.nth(index + 1);
    await expect(row.getByRole('time')).toHaveAttribute('datetime', new Date(timestamps[3 - index]).toISOString());
    await expect(row.getByRole('time')).toHaveText(/\d{2}:\d{2}:\d{2}/);
    await expect(row.getByRole('cell').last()).toHaveText(value === null ? 'No reading' : `${value}%`);
    await expect(row.getByRole('cell', { name: '5 hours', exact: true })).toBeVisible();
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => table.evaluate(element => element.getBoundingClientRect().right)).toBeLessThanOrEqual(390);
  await page.keyboard.press('Space');
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(table).toHaveCount(0);
});

test('subscription burndown compares accounts per window and fits a phone', async ({ mockedPage: page }) => {
  const now = Date.now();
  const interval = 300_000;
  const reset = (hours: number) => new Date(now + hours * 3_600_000).toISOString();
  const account = (id: string, name: string, index: number) => ({ sampledAt: now - (2 - index) * interval, provider: {
    id, name, status: 'ok', windows: [
      { name: '5 hours', usedPercent: 10 * (index + 1), resetsAt: reset(2) },
      { name: '7 days', usedPercent: 60 + index, resetsAt: reset(96) },
    ],
  } });
  await page.route('**/api/provider-usage/history?*', route => route.fulfill({ json: {
    sampleIntervalMs: interval,
    samples: [0, 1, 2].flatMap(index => [account('claude', 'Work', index), account('codex', 'Personal', index)]),
  } }));
  await page.goto('/analytics/subscription');
  const card = page.getByRole('region', { name: 'Work' });
  await expect(card.getByText('38% left')).toBeVisible();
  await expect(card.getByText(/At this pace, empty/)).toBeVisible();
  await expect(card.getByRole('img', { name: /5 hours: 1 windows? used, highest 30%/ })).toBeVisible();
  await page.getByRole('tab', { name: 'Compare accounts' }).click();
  await expect(page.getByRole('img', { name: '5 hours usage by account' })).toBeVisible();
  await expect(page.getByRole('region', { name: '7 days' }).getByRole('listitem')).toHaveText(['Work62% used', 'Personal62% used']);
  await page.reload();
  await expect(page.getByRole('tab', { name: 'Compare accounts' })).toHaveAttribute('aria-selected', 'true');
  await page.setViewportSize({ width: 390, height: 844 });
  for (const tab of ['Compare accounts', 'Burndown']) {
    await page.getByRole('tab', { name: tab }).click();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    const right = await page.getByRole('img', { name: /usage by account|usage history/ }).first().evaluate(element => element.getBoundingClientRect().right);
    expect(right).toBeLessThanOrEqual(390);
  }
});

test('provider usage popover colors quotas by their projected pace', async ({ mockedPage: page }) => {
  const reset = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString();
  await page.route(/\/api\/provider-usage(\?.*)?$/, route => route.fulfill({ json: { providers: [{
    id: 'claude', name: 'Work', status: 'ok', refreshedAt: reset(0), windows: [
      { name: '5 hours', usedPercent: 88, resetsAt: reset(0.25) },
      { name: '7 days', usedPercent: 55, resetsAt: reset(108) },
    ],
  }] } }));
  await page.goto('/');
  await page.getByRole('button', { name: 'Provider usage' }).click();
  const popover = page.getByRole('dialog', { name: 'Provider usage' });
  const warning = await page.evaluate(() => {
    const probe = document.body.appendChild(document.createElement('i'));
    probe.style.color = 'var(--warning)';
    const { color } = getComputedStyle(probe);
    probe.remove();
    return color;
  });
  await expect(popover.getByText('55% used')).toHaveCSS('color', warning);
  await expect(popover.getByRole('progressbar', { name: 'Work 7 days usage' })).toHaveAccessibleDescription('Runs out before the reset at this pace');
  await expect(popover.getByText('88% used')).not.toHaveCSS('color', warning);
});
