import { test, expect, MOCK_SESSION } from './fixtures';

test('shows backend uptime on Resources instead of the session sidebar', async ({ mockedPage: page }) => {
  let statsRequests = 0;
  await page.route('/api/system/stats', (route) => {
    statsRequests += 1;
    return route.fulfill({ json: { uptime: 3661 } });
  });
  await page.route('/api/machines', (route) => route.fulfill({ json: [
    { key: 'local', remoteId: 'local', name: 'Local machine', local: true, online: true },
  ] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  await expect(page.getByTestId('session-sidebar')).toBeVisible();
  await expect(page.getByRole('button', { name: /system stats/i })).toHaveCount(0);
  await expect(page.getByTitle('Backend memory usage')).toHaveCount(0);
  expect(statsRequests).toBe(0);

  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByText('Activity', { exact: true })).toHaveCount(0);
  await page.getByTestId('session-sidebar').getByRole('button', { name: 'Local machine: usage unavailable' }).click();
  await expect(page.getByText('Backend uptime: 1h 1m')).toBeVisible();
  await page.reload();
  await expect(page.getByText('Backend uptime: 1h 1m')).toBeVisible();
  await page.getByRole('button', { name: 'Close activity' }).click();
  await expect(page.getByTestId('session-sidebar').getByRole('button', { name: 'Background tasks' })).toHaveCount(0);
  await page.getByTestId('session-sidebar').getByRole('button', { name: 'Local machine: usage unavailable' }).click();
  await page.getByRole('tab', { name: 'Background tasks' }).click();
  await expect(page.getByRole('tab', { name: 'Background tasks' })).toHaveAttribute('aria-selected', 'true');
});

test('phone Activity closes to its sidebar opener after changing tabs and filters', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route('/api/machines', (route) => route.fulfill({ json: [
    { key: 'local', name: 'Local machine', local: true, online: true },
  ] }));
  await page.goto('/sessions');
  await page.getByRole('button', { name: 'More', exact: true }).click();
  const more = page.getByRole('dialog', { name: 'More destinations' });
  await expect(more).toBeVisible();
  await expect(more.getByText('Activity', { exact: true })).toHaveCount(0);
  await page.goto(`/session/${MOCK_SESSION.id}`);
  await page.getByRole('button', { name: 'Open session details' }).click();
  await page.getByRole('button', { name: 'Open session list' }).click();
  const machine = page.getByTestId('session-sidebar').getByRole('button', { name: 'Local machine: usage unavailable' });
  await machine.click();
  await expect(page.getByRole('tab', { name: 'Resources' })).toHaveAttribute('aria-selected', 'true');
  await page.getByRole('tab', { name: 'Background tasks' }).click();
  await page.getByLabel('Task status').selectOption('running');
  await page.getByRole('button', { name: 'Close activity' }).click();
  await expect(machine).toBeFocused();
  await expect(page.getByRole('dialog', { name: 'Activity' })).toHaveCount(0);
  await machine.click();
  await page.goBack();
  await expect(machine).toBeVisible();
  await expect(page.getByRole('dialog', { name: 'Activity' })).toHaveCount(0);
  await machine.click();
  await page.getByRole('tab', { name: 'Background tasks' }).click();
  await page.getByLabel('Task status').selectOption('running');
  const clearFilters = page.getByRole('button', { name: 'Clear filters' });
  await clearFilters.press('Enter');
  await expect(clearFilters).toHaveCount(0);
  await expect(page.locator('body')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Activity' })).toHaveCount(0);
  await expect(machine).toBeFocused();
  await page.goBack();
  await expect(page.getByTestId('session-sidebar')).toBeHidden();
});

test('phone offline details consume Back and Escape before the session sidebar', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route('/api/machines', (route) => route.fulfill({ json: [
    { key: 'offline', name: 'Offline machine', online: false },
  ] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  await page.getByRole('button', { name: 'Open session details' }).click();
  await page.getByRole('button', { name: 'Open session list' }).click();
  const sidebar = page.getByTestId('session-sidebar');
  await sidebar.getByRole('button', { name: '+1 offline' }).click();
  const machine = sidebar.getByRole('button', { name: 'Offline machine: offline' });
  const dialog = page.getByRole('dialog', { name: 'Offline machine' });
  await machine.click();
  await expect(dialog).toBeVisible();
  await page.goBack();
  await expect(dialog).toHaveCount(0);
  await expect(machine).toBeFocused();
  await machine.click();
  await expect(dialog).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(machine).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(sidebar).toBeHidden();
});
