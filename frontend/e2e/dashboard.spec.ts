/**
 * e2e: Dashboard (Sessions / Projects / Analytics / Settings views)
 *
 * Covers:
 *  - All sidebar links are visible and navigable
 *  - Sessions tab renders the session table with mock data
 *  - Time-range filter buttons are rendered and change the active state
 *  - Projects tab renders a project row with mock data
 *  - Analytics renders metrics, logs, and usage filters
 *  - Settings tab renders the bell sound toggle
 *  - Clicking a session row navigates to the session detail page
 *  - Clicking a project row navigates to the project detail page
 *  - Archive button is present on each session row
 *  - First-use empty state when the sessions list is empty
 */

import { test, expect, MOCK_SESSION, MOCK_SESSION_2, MOCK_PROJECT } from './fixtures';

test('Home returns to the last opened active session', async ({ mockedPage: page }) => {
  await page.goto(`/session/${MOCK_SESSION_2.id}`);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  const nav = page.getByRole('navigation', { name: 'Main navigation' });
  await nav.getByRole('link', { name: 'Sessions' }).click();
  await expect(page).toHaveURL('/sessions');
  await nav.getByRole('link', { name: 'Home' }).click();

  await expect(page).toHaveURL(`/session/${MOCK_SESSION_2.id}`);
});

// ---------------------------------------------------------------------------
// Root redirect (/)
// ---------------------------------------------------------------------------

test('/ redirects to the latest session when sessions exist', async ({ mockedPage: page }) => {
  await page.goto('/');
  // The first session returned by /api/sessions is the redirect target.
  await expect(page).toHaveURL(`/session/${MOCK_SESSION.id}`);
});

test('/ redirects to /session/new when no sessions exist', async ({ mockedPage: page }) => {
  await page.route('/api/sessions*', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.goto('/');
  await expect(page).toHaveURL('/session/new');
});

// ---------------------------------------------------------------------------
// Sessions tab
// ---------------------------------------------------------------------------

test('time-range selection updates the URL by mouse and keyboard', async ({ mockedPage: page }) => {
  await page.goto('/sessions?t=24');
  const range7d = page.getByRole('radio', { name: '7d', exact: true });
  await range7d.click();
  await expect(range7d).toBeChecked();
  await expect(page).toHaveURL(/[?&]t=168/);
  await range7d.press('ArrowRight');
  await expect(page.getByRole('radio', { name: '30d', exact: true })).toBeChecked();
  await expect(page).toHaveURL(/[?&]t=720/);
});

test('project time ranges preserve the archive filter and survive reload', async ({ mockedPage: page }) => {
  await page.goto(`/project/${encodeURIComponent('/home/user/projects/myapp')}?t=24&a=1`);
  const range = page.getByRole('radiogroup', { name: 'Time range' });
  await expect(range.getByRole('radio', { name: '24h', exact: true })).toBeChecked();
  await range.getByRole('radio', { name: 'All', exact: true }).click();
  await expect(range.getByRole('radio', { name: 'All', exact: true })).toBeChecked();
  await expect(page).toHaveURL(/[?&]t=0/);
  await expect(page).toHaveURL(/[?&]a=1/);
  await page.reload();
  await expect(range.getByRole('radio', { name: 'All', exact: true })).toBeChecked();
});

test('pressing Enter on a focused session row navigates to session detail', async ({
  mockedPage: page,
}) => {
  await page.goto('/sessions');
  // The row-wide onClick is mouse-only, so the row's primary cell has to
  // expose a real link: reachable with Tab, activated with Enter.
  const rowLink = page.getByRole('link', { name: /Fix the login bug/ });
  await expect(rowLink).toBeVisible();

  await rowLink.focus();
  await expect(rowLink).toBeFocused();

  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(`/session/${MOCK_SESSION.id}`);
});

test('sessions tab shows empty state when no sessions', async ({ mockedPage: page }) => {
  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([]),
    }),
  );
  await page.goto('/sessions');
  await expect(page.getByRole('heading', { name: 'No sessions yet' })).toBeVisible();
});

// ---------------------------------------------------------------------------
// Projects tab
// ---------------------------------------------------------------------------

test('clicking a project row navigates to project detail', async ({ mockedPage: page }) => {
  await page.goto('/projects');
  await page.locator('td', { hasText: 'myapp' }).first().click();
  await expect(page).toHaveURL(
    `/project/${encodeURIComponent(MOCK_PROJECT.directory)}`,
  );
});

// ---------------------------------------------------------------------------
// Analytics performance and logs
// ---------------------------------------------------------------------------

test('log tabs navigate without activating until Enter or Space', async ({ mockedPage: page }) => {
  await page.goto('/analytics/logs');
  const project = page.getByRole('tab', { name: 'Project Log' });
  const request = page.getByRole('tab', { name: 'Request Log' });
  await project.focus();
  await project.press('End');
  await expect(request).toBeFocused();
  await expect(project).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tabpanel', { name: 'Project Log' })).toBeVisible();
  await request.press('Enter');
  await expect(request).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tabpanel', { name: 'Request Log' })).toBeVisible();
  await request.press('Home');
  await expect(project).toBeFocused();
  await project.press('Space');
  await expect(project).toHaveAttribute('aria-selected', 'true');
});

// ---------------------------------------------------------------------------
// Analytics overview
// ---------------------------------------------------------------------------

