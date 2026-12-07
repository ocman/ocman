import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('phone filter selections survive closing, and desktop keeps its inline filters', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route('/api/sessions*', route => route.fulfill({ json: [
    { ...MOCK_SESSION, status: 'busy' }, { ...MOCK_SESSION_2, status: 'waiting', parentId: MOCK_SESSION.id },
  ] }));
  await page.goto('/sessions');
  const toggle = page.getByRole('button', { name: 'Filter sessions' });
  await toggle.click();
  await page.getByRole('checkbox', { name: 'Show children', exact: true }).uncheck();
  await toggle.click();
  await expect(page.getByRole('link', { name: /Refactor auth module/ })).toHaveCount(0);
  await expect(toggle).toHaveClass(/oc-button--accent/);
  await toggle.click();
  await expect(page.getByRole('checkbox', { name: 'Show children', exact: true })).not.toBeChecked();
  await page.setViewportSize({ width: 641, height: 844 });
  await expect(toggle).toHaveCount(0);
  await expect(page.getByRole('radiogroup', { name: 'Time range' })).toBeVisible();
  await expect(page.getByRole('link', { name: /Refactor auth module/ })).toBeVisible();
});

test('project options opened from the icon fit the phone and preserve scope selection', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 320, height: 844 });
  await page.goto('/sessions');
  const project = page.getByRole('button', { name: 'Choose project' });
  await project.click();
  await page.getByRole('combobox', { name: 'Project scope' }).click();
  const option = page.getByRole('option', { name: 'projects/myapp', exact: true });
  await expect(option).toBeVisible();
  const box = (await option.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(320);
  await option.click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(project).toHaveClass(/oc-button--accent/);
  await expect(project).toBeFocused();
});

test('phone filters can widen a retained time range and fetch older sessions', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const older = { ...MOCK_SESSION_2, timeUpdated: Date.now() - 48 * 3600_000 };
  await page.route('/api/sessions*', route => {
    const params = new URL(route.request().url()).searchParams;
    const since = params.has('sinceHours')
      ? Date.now() - Number(params.get('sinceHours')) * 3600_000
      : Number(params.get('since'));
    return route.fulfill({ json: since > older.timeUpdated ? [MOCK_SESSION] : [MOCK_SESSION, older] });
  });
  await page.goto('/sessions?t=12');
  await expect(page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
  await expect(page.getByRole('link', { name: /Refactor auth module/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'Filter sessions' }).click();
  const range = page.getByRole('radiogroup', { name: 'Time range' });
  await expect(range.getByRole('radio', { name: '12h' })).toBeChecked();
  await range.getByRole('radio', { name: '7d' }).click();
  await expect(range.getByRole('radio', { name: '7d' })).toBeChecked();
  await expect(page).toHaveURL(/t=168/);
  await expect(page.getByRole('link', { name: /Refactor auth module/ })).toBeVisible();
});
