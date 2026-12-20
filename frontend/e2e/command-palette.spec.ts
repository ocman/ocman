/**
 * e2e: Command palette
 *
 * Covers:
 *  - Palette is not visible on initial load
 *  - Palette opens from a focused navigation control
 *  - Alt+Space keyboard shortcut opens the palette
 *  - ESC closes the palette
 *  - Clicking the backdrop closes the palette
 *  - Default state shows nav items (Sessions, Projects, Analytics)
 *  - Typing ">" prefix shows command items only
 *  - Typing a session title filters to matching sessions
 *  - Keyboard ArrowDown/Up moves selection
 *  - Enter on a nav item navigates to that route
 *  - Typing "stat" keeps the old Stats command alias
 *
 * Wait for the session list before dispatching shortcuts on a cold load.
 */

import { test, expect, MOCK_SESSION } from './fixtures';

// ---------------------------------------------------------------------------
// Visibility
// ---------------------------------------------------------------------------

test('command palette is hidden on page load', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.locator('.oc-cmd-backdrop')).toHaveCount(0);
});

test('Alt+Space opens the palette from a focused navigation control', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  await page.getByRole('button', { name: 'Collapse navigation' }).press('Alt+Space');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await expect(input).toBeFocused();
  await expect(input.locator('..')).toHaveCSS('border-bottom-color', 'rgb(137, 180, 250)');
});

test('Alt+Space opens the command palette', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  await page.locator('body').click();
  await page.keyboard.press('Alt+Space');
  await expect(page.locator('.oc-cmd-palette')).toBeVisible({ timeout: 3_000 });
});

test('Escape closes the command palette and restores focus', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  const origin = page.getByRole('button', { name: 'Collapse navigation' });
  await origin.focus();
  await page.keyboard.press('Alt+Space');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await expect(input).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(input).toHaveCount(0);
  await expect(origin).toBeFocused();
});

test('clicking backdrop closes the palette', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  const origin = page.getByRole('button', { name: 'Collapse navigation' });
  await origin.focus();
  await page.keyboard.press('Alt+Space');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await expect(input).toBeFocused();
  // Click on the backdrop (outside the palette box)
  await page.locator('.oc-cmd-backdrop').click({ position: { x: 10, y: 10 } });
  await expect(input).toHaveCount(0);
  await expect(origin).toBeFocused();
});

// ---------------------------------------------------------------------------
// Helper to open palette via shortcuts for content tests
// ---------------------------------------------------------------------------

async function openPaletteStore(page: import('@playwright/test').Page, mode: 'command' | 'search' | 'project' = 'command') {
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  await page.locator('body').click();
  if (mode === 'search') {
    await page.keyboard.press('Alt+f');
  } else {
    await page.keyboard.press('Alt+Space');
  }
  await expect(page.locator('.oc-cmd-palette')).toBeVisible({ timeout: 3_000 });
}

test('search options can include plugin sessions', async ({ mockedPage: page }) => {
  const pluginTitle = 'Plugin build session';
  const pluginSession = { ...MOCK_SESSION, id: 'ocm_plugin_test', title: pluginTitle, origin: 'plugin' };
  await page.route(/\/api\/sessions\?(?=.*\blimit=100\b)/, route => {
    const excludePlugins = new URL(route.request().url()).searchParams.get('excludePluginSessions') === '1';
    return route.fulfill({ json: excludePlugins ? [MOCK_SESSION] : [MOCK_SESSION, pluginSession] });
  });
  await page.goto('/sessions');
  await openPaletteStore(page, 'search');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await expect(page.getByRole('option', { name: new RegExp(MOCK_SESSION.title) })).toBeVisible();
  const pluginResult = page.getByRole('option', { name: /Plugin build session/ });
  await expect(pluginResult).toHaveCount(0);

  const options = page.getByRole('button', { name: 'Search options' });
  await options.click();
  const toggle = page.getByRole('menuitemcheckbox', { name: 'Include plugin sessions' });
  await expect(toggle).not.toBeChecked();
  await toggle.click();
  await expect(pluginResult).toBeVisible();
  await expect(input).toBeFocused();

  await options.press('Enter');
  await expect(toggle).toBeChecked();
  await page.keyboard.press('Escape');
  await expect(toggle).toHaveCount(0);
  await expect(input).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(options).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(input).toHaveCount(0);
});

test('session search keeps its selection when a later result ranks above it', async ({ mockedPage: page }) => {
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route(/\/api\/sessions\?(?=.*\blimit=100\b)/, async route => {
    await gate;
    await route.fulfill({ json: [{ ...MOCK_SESSION, title: 'Release notes' }] });
  });
  await page.route('**/api/sessions/search', route => route.fulfill({ json: { matches: [{
    id: 'ocm_earlier', title: 'Polish the settings view', directory: '/demo', timeUpdated: 1,
    snippet: 'Found “release” in the conversation',
  }] } }));
  await page.goto('/sessions');
  await openPaletteStore(page, 'search');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await input.fill('release');
  const earlier = page.getByRole('option', { name: /Polish the settings view/ });
  try {
    await expect(earlier).toHaveAttribute('aria-selected', 'true');
  } finally {
    release();
  }
  await expect(page.getByRole('option', { name: /Release notes/ })).toBeVisible();
  await expect(earlier).toHaveAttribute('aria-selected', 'true');
  if (process.env.OCMAN_SCREENSHOTS) await page.screenshot({ path: `${process.env.OCMAN_SCREENSHOTS}/search-selection.png` });
});

// ---------------------------------------------------------------------------
// Default content
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Filtering
// ---------------------------------------------------------------------------

test('selecting wt opens the worktree form modal', async ({ mockedPage: page }) => {
  await page.route('**/api/worktree/default-base-ref?**', (route) => route.fulfill({ json: { baseRef: 'main' } }));
  let submissions = 0;
  await page.route('**/api/worktree/create-and-launch', (route) => {
    submissions++;
    return route.fulfill({ status: 409, json: { error: 'Test submission' } });
  });
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  await page.getByRole('button', { name: 'Collapse navigation' }).focus();
  await page.keyboard.press('Alt+Space');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await input.fill('>wt');
  await input.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'New worktree session', exact: true });
  await expect(dialog).toBeVisible();
  await expect.poll(() => dialog.evaluate(element => element.contains(document.activeElement))).toBe(true);
  await expect(page.getByRole('heading', { name: 'New worktree session', exact: true })).toBeVisible();
  await page.getByRole('combobox', { name: 'Project', exact: true }).click();
  await page.getByRole('option', { name: '/home/user/projects/myapp', exact: true }).click();
  const base = page.getByRole('textbox', { name: 'Base ref', exact: true });
  await expect(base).toHaveValue('main');
  await base.fill('refs/remotes/origin/develop');
  const branch = page.getByRole('textbox', { name: 'Branch', exact: true });
  await branch.fill('feature/custom');
  await page.getByRole('combobox', { name: 'Project', exact: true }).click();
  const search = page.getByRole('textbox', { name: 'Search projects' });
  await search.fill('myapp');
  await search.press('Enter');
  expect(submissions).toBe(0);
  await search.press('Escape');
  await expect(page.getByRole('dialog', { name: 'New worktree session', exact: true })).toBeVisible();
  await expect(branch).toHaveValue('feature/custom');
  await expect(base).toHaveValue('refs/remotes/origin/develop');
  await branch.press('Enter');
  await expect(page.getByRole('alert')).toContainText('Test submission');
  expect(submissions).toBe(1);
});

// ---------------------------------------------------------------------------
// Keyboard navigation
// ---------------------------------------------------------------------------

test('ArrowDown moves selection to next item', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  // First item is selected by default
  const firstItem = page.locator('.oc-cmd-item').first();
  await expect(firstItem).toHaveClass(/oc-cmd-item--selected/);

  await page.keyboard.press('ArrowDown');
  // First item should no longer be selected
  await expect(firstItem).not.toHaveClass(/oc-cmd-item--selected/);
  // Second item should now be selected
  const secondItem = page.locator('.oc-cmd-item').nth(1);
  await expect(secondItem).toHaveClass(/oc-cmd-item--selected/);
});

// ---------------------------------------------------------------------------
// Activation via Enter
// ---------------------------------------------------------------------------

test('Enter commits IME text without activating the selected command', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
  await page.getByRole('button', { name: 'Collapse navigation' }).focus();
  await page.keyboard.press('Alt+Space');
  const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
  await input.fill('usage');
  await expect(page.getByRole('option', { name: /usage/i, selected: true })).toBeVisible();
  await input.dispatchEvent('keydown', { key: 'Enter', isComposing: true, bubbles: true, cancelable: true });
  await expect(input).toBeFocused();
  await expect(page).toHaveURL('/sessions');
  await input.press('Enter');
  await expect(page).toHaveURL('/analytics/overview');
});

// ---------------------------------------------------------------------------
// Session item activation
// ---------------------------------------------------------------------------

test('clicking a session item in search palette navigates to session', async ({
  mockedPage: page,
}) => {
  await page.goto('/sessions');
  // Open search palette
  await openPaletteStore(page, 'search');

  // The mock sessions should be listed immediately (no query)
  const sessionItem = page.locator('.oc-cmd-title', { hasText: MOCK_SESSION.title });
  await expect(sessionItem).toBeVisible({ timeout: 3_000 });
  await sessionItem.click();

  await expect(page).toHaveURL(`/session/${MOCK_SESSION.id}`);
});
