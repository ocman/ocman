import { expect, MOCK_PROJECT, test } from './fixtures';

for (const viewport of [{ width: 1280, height: 720 }, { width: 390, height: 640 }]) {
  test(`can select and merge a target down the project list at ${viewport.width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize(viewport);
    const source = { ...MOCK_PROJECT, directory: '/source' };
    const projects = Array.from({ length: 20 }, (_, i) => ({
      ...MOCK_PROJECT, directory: `/project-${String(i).padStart(2, '0')}`,
    }));
    await page.route(/\/api\/projects(\?|$)/, (route) => route.fulfill({ json: [source, ...projects] }));
    await page.route('/api/project/merge', (route) => route.fulfill({ json: { ok: true } }));
    await page.goto('/projects');
    await page.getByRole('button', { name: 'Merge /source' }).click();
    const dialog = page.getByRole('dialog', { name: 'Merge project' });
    await dialog.getByRole('combobox', { name: 'Target project' }).click();
    const target = dialog.getByRole('option', { name: '/project-19', exact: true });
    await dialog.getByRole('listbox').evaluate(el => { el.scrollTop = el.scrollHeight; });
    // Scrolling only the results must bring the last target into the visible dialog.
    expect(await target.evaluate(el => {
      const { x, y, width, height } = el.getBoundingClientRect();
      return el.contains(document.elementFromPoint(x + width / 2, y + height / 2));
    })).toBe(true);
    await target.click();
    await expect(dialog.getByRole('combobox', { name: 'Target project' })).toBeFocused();
    const request = page.waitForRequest(req => req.method() === 'POST' && new URL(req.url()).pathname === '/api/project/merge');
    await dialog.getByRole('button', { name: 'Merge', exact: true }).click();
    expect((await request).postDataJSON()).toEqual({ source: { directory: '/source' }, target: { directory: '/project-19' } });
    await expect(dialog).toBeHidden();
  });
}
