import { test, expect } from './fixtures';

test('diagnostic opt-out persists without stopping export before a restart', async ({ mockedPage: page }) => {
  let allowed = true;
  let usageWrites = 0;
  await page.route('**/api/settings/otel-export', async route => {
    if (route.request().method() === 'POST') {
      ({ allowed } = route.request().postDataJSON());
    }
    await route.fulfill({ json: { allowed, active: true } });
  });
  await page.route('**/api/settings/usage-collection', route => {
    if (route.request().method() === 'POST') usageWrites++;
    return route.fulfill({ json: { enabled: true, relayUrl: 'https://relay.example.com/v1/usage', version: 'dev' } });
  });

  await page.goto('/settings?tab=privacy');
  const toggle = page.getByRole('checkbox', { name: 'Allow OpenTelemetry export' });
  await expect(toggle).toBeChecked();
  await toggle.click();
  await expect(toggle).not.toBeChecked();
  await page.reload();
  await expect(toggle).toBeEnabled();
  await expect(toggle).not.toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Send usage reports' })).toBeChecked();
  expect(usageWrites).toBe(0);
  await expect(page.getByText(/This instance is exporting diagnostics.*after restarting Ocman/)).toBeVisible();
  await page.screenshot({ path: test.info().outputPath('telemetry-settings.png'), animations: 'disabled' });
});
