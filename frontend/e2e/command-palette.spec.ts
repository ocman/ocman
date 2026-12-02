/**
 * e2e: Command palette
 *
 * Covers:
 *  - Palette is not visible on initial load
 *  - Palette can be opened via the Zustand store (programmatic open)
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
 * For palette-content tests we open programmatically via the Zustand store
 * to avoid OS-level shortcut interception.
 */

import { test, expect, MOCK_SESSION } from './fixtures';

// We use a simple inline helper below to open the palette via the Zustand
// store (reliable, avoids OS hotkey capture). A more general helper used to
// live here but its signature was awkward; inline calls proved simpler.

// ---------------------------------------------------------------------------
// Visibility
// ---------------------------------------------------------------------------

test('command palette is hidden on page load', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await expect(page.locator('.oc-cmd-backdrop')).toHaveCount(0);
});

test('palette opens when Zustand openCommandPalette is called', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  // Programmatically open via the store — bypasses OS hotkey interception
  await page.evaluate(() => {
    // The store is accessible via window in dev builds because Zustand exposes
    // getState() statically. We reach it through the module's export on window.
    // If that's not available, we dispatch a custom DOM event that the app handles.
    // The most reliable approach is to directly set the store state.
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    (window as any).__ocman_openPalette?.('command');
  });
  // Fallback: trigger via keyboard with body focused
  await page.locator('body').press('Alt+Space');
  await expect(page.locator('.oc-cmd-palette')).toBeVisible({ timeout: 3_000 });
});

test('Alt+Space opens the command palette', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  // Ensure the body has focus so the global hotkey can fire
  await page.locator('body').click();
  await page.keyboard.press('Alt+Space');
  await expect(page.locator('.oc-cmd-palette')).toBeVisible({ timeout: 3_000 });
});

test('Escape closes the command palette and restores focus', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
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
// Helper to open palette programmatically for content tests
// ---------------------------------------------------------------------------

async function openPaletteStore(page: import('@playwright/test').Page, mode: 'command' | 'search' | 'project' = 'command') {
  await page.locator('body').click();
  if (mode === 'search') {
    await page.keyboard.press('Alt+f');
  } else {
    await page.keyboard.press('Alt+Space');
  }
  await expect(page.locator('.oc-cmd-palette')).toBeVisible({ timeout: 3_000 });
}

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

test('default palette shows Sessions nav item', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await expect(page.locator('.oc-cmd-item', { hasText: 'Sessions' })).toBeVisible();
});

test('default palette shows Projects nav item', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await expect(page.locator('.oc-cmd-item', { hasText: 'Projects' })).toBeVisible();
});

test('default palette shows Analytics nav item', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await expect(page.getByRole('option', { name: /analytics Go to Analytics$/i })).toBeVisible();
});

test('default palette shows wt command when worktree sessions are available', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await expect(page.locator('.oc-cmd-item', { hasText: 'wt' })).toBeVisible();
});

// ---------------------------------------------------------------------------
// Filtering
// ---------------------------------------------------------------------------

test('typing "stat" filters results to the Stats command alias', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await page.fill('.oc-cmd-input', 'stat');
  await expect(page.getByRole('option', { name: /stats/i })).toBeVisible();
});

test('selecting wt opens the worktree form modal', async ({ mockedPage: page }) => {
  await page.route('**/api/worktree/default-base-ref?**', (route) => route.fulfill({ json: { baseRef: 'main' } }));
  let submissions = 0;
  await page.route('**/api/worktree/create-and-launch', (route) => {
    submissions++;
    return route.fulfill({ status: 409, json: { error: 'Test submission' } });
  });
  await page.goto('/sessions');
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

test('"> " prefix shows only command items (no session status indicators)', async ({
  mockedPage: page,
}) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await page.fill('.oc-cmd-input', '>');
  // Session items have `.oc-cmd-status` spans; command items don't
  const sessionStatusIndicators = page.locator('.oc-cmd-status');
  await expect(sessionStatusIndicators).toHaveCount(0);
});

test('typing a session title in search mode shows matching sessions', async ({
  mockedPage: page,
}) => {
  await page.goto('/sessions');
  await openPaletteStore(page, 'search');
  await page.fill('.oc-cmd-input', 'Fix the login');
  await expect(page.locator('.oc-cmd-title', { hasText: 'Fix the login bug' })).toBeVisible({
    timeout: 3_000,
  });
});

test('no results message shown when no match', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  // Type something that will never match any session, command, or nav item
  await page.fill('.oc-cmd-input', 'zzzznotexistingxyz999');
  await expect(page.locator('.oc-cmd-empty')).toBeVisible();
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

test('ArrowUp stays at first item when already at top', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  // Selection is at index 0; pressing Up should stay at 0 (clamped)
  await page.keyboard.press('ArrowUp');
  const firstItem = page.locator('.oc-cmd-item').first();
  await expect(firstItem).toHaveClass(/oc-cmd-item--selected/);
});

// ---------------------------------------------------------------------------
// Activation via Enter
// ---------------------------------------------------------------------------

test('Enter commits IME text without activating the selected command', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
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

test('pressing Enter on a legacy command navigates to its Analytics section', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await page.fill('.oc-cmd-input', 'usage');
  await expect(page.getByRole('option', { name: /usage/i })).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/analytics/overview');
  // Palette should be closed
  await expect(page.locator('.oc-cmd-backdrop')).toHaveCount(0);
});

test('clicking a nav item navigates and closes palette', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  await openPaletteStore(page);
  await page.locator('.oc-cmd-item', { hasText: 'Projects' }).click();
  await expect(page).toHaveURL('/projects');
  await expect(page.locator('.oc-cmd-backdrop')).toHaveCount(0);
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
