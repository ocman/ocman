import { test, expect, MOCK_SESSION } from './fixtures';

test('recent Home has no badge for hidden history while current sessions are running or viewed', async ({ mockedPage: page }) => {
  const running = { ...MOCK_SESSION, id: 'running', title: 'Current work', status: 'busy' };
  const viewed = { ...MOCK_SESSION, id: 'viewed', title: 'Already viewed', seen: true };
  const factory = { ...MOCK_SESSION, id: 'factory', title: 'Old hidden Factory run', status: 'interrupted', factoryAttemptId: 'attempt' };
  await page.route(/\/api\/sessions(\?|$)/, route => route.fulfill({ json: [running, viewed, factory] }));
  await page.route('/api/sessions/notify*', route => route.fulfill({ json: [
    { ...running, status: 'waiting' }, { ...viewed, seen: false }, factory,
    { ...MOCK_SESSION, id: 'missing', title: 'Notification-only history' },
  ] }));
  await page.goto('/');
  await expect(page.getByText(running.title, { exact: true })).toBeVisible();
  await expect(page.getByText(viewed.title, { exact: true })).toBeVisible();
  const navigation = page.getByRole('navigation', { name: 'Main navigation' });
  await expect(navigation.getByRole('link', { name: 'Home', exact: true })).toHaveText('Home');
  await expect(page.getByText(factory.title, { exact: true })).not.toBeVisible();
  await expect(page.getByText('Notification-only history', { exact: true })).not.toBeVisible();
});

