import { createRequire } from 'node:module';
import { readFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

const require = createRequire(import.meta.url);
test.use({ serviceWorkers: 'block' });
test.skip(process.env.E2E_USE_DEV_SERVER === '1', 'Tests production chunks and font subsets');

test('a failed details import does not take down the thread', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(), messages: [], parts: [], totalMessages: 0,
  } }));
  await page.route(/\/assets\/RightPanel-[^/]+\.js$/, route => route.abort());
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const composer = page.getByTestId('conversation-composer').getByRole('textbox');
  await composer.fill('Draft stays in my composer');
  await page.getByRole('button', { name: 'Open session details' }).click();
  await expect(page.getByRole('heading', { name: "Couldn't load this view" })).toBeVisible();
  await expect(page.getByTestId('session-layout')).toBeVisible();
  await page.getByRole('button', { name: 'Close session details' }).click();
  await expect(composer).toHaveValue('Draft stays in my composer');
});

test('startup and on-demand font slices retain their Bootstrap glyphs', async ({ mockedPage: page }) => {
  const css = require.resolve('bootstrap-icons/font/bootstrap-icons.css');
  const reference = await readFile(join(dirname(css), 'fonts', 'bootstrap-icons.woff2'));
  await page.route('**/reference-bootstrap.woff2', route => route.fulfill({ contentType: 'font/woff2', body: reference }));
  await page.goto('/sessions');
  await expect(page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
  for (const [icon, subset] of [['inbox', /\/bootstrap-icons-0-/], ['journal-text', /\/bootstrap-icons-[1-9]\d*-/]] as const) {
    const result = await page.evaluate(async (name) => {
      const face = await new FontFace('bootstrap-reference', 'url(/reference-bootstrap.woff2)').load();
      document.fonts.add(face);
      const el = document.createElement('i');
      el.className = `bi bi-${name}`;
      document.body.append(el);
      const glyph = getComputedStyle(el, '::before').content.slice(1, -1);
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 64;
      const ctx = canvas.getContext('2d')!;
      function draw(family: string) {
        ctx.clearRect(0, 0, 64, 64);
        ctx.font = `48px ${family}`;
        ctx.fillText(glyph, 2, 52);
        return canvas.toDataURL();
      }
      const faces = await document.fonts.load('48px bootstrap-icons', glyph);
      const sameGlyph = draw('bootstrap-icons') === draw('bootstrap-reference');
      el.remove();
      return { glyph, faces: faces.length, sameGlyph, fonts: performance.getEntriesByType('resource').map(e => e.name) };
    }, icon);
    expect(result.glyph).toHaveLength(1);
    expect(result.faces).toBe(1);
    expect(result.sameGlyph).toBe(true);
    expect(result.fonts).toEqual(expect.arrayContaining([expect.stringMatching(subset)]));
  }
});
