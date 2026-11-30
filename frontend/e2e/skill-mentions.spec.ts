import { test, expect, MOCK_SESSION } from './fixtures';

test('a file-backed skill mention opens the skill explorer', async ({ mockedPage: page }, testInfo) => {
  const session = MOCK_SESSION;
  await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), route => route.fulfill({ json: {
    session,
    messages: [{ id: 'u1', sessionId: session.id, timeCreated: 2000, data: { role: 'user' } }],
    parts: [{ id: 'p1', sessionId: session.id, messageId: 'u1', data: { type: 'text', text: '@review-pr 17' } }],
    totalMessages: 1,
  } }));
  await page.route(`/api/session/${session.id}/commands?*`, route => route.fulfill({ json: [
    { name: 'review-pr', source: 'skill', hasSkillFiles: true },
  ] }));
  await page.route(`/api/session/${session.id}/skill-files?*`, route => {
    const params = new URL(route.request().url()).searchParams;
    expect(params.get('platform')).toBe(session.platform);
    expect(params.get('name')).toBe('review-pr');
    const path = params.get('path');
    if (!path) return route.fulfill({ json: { list: { root: '', files: ['SKILL.md', 'references/checklist.md'] } } });
    const content = path === 'SKILL.md' ? '# Review a pull request\n\nRead the diff, run relevant tests, and report findings.' : '# Review checklist';
    return route.fulfill({ json: { file: { path, size: content.length, content } } });
  });

  await page.goto(`/session/${session.id}`);
  await page.getByRole('button', { name: '@review-pr', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: '@review-pr' });
  await expect(dialog.getByRole('heading', { name: 'Review a pull request' })).toBeVisible();
  await expect(dialog.getByRole('treeitem', { name: 'SKILL.md' })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('skill-explorer.png') });
  await dialog.getByRole('treeitem', { name: 'references' }).click();
  await dialog.getByRole('treeitem', { name: 'checklist.md' }).click();
  await expect(dialog.getByRole('heading', { name: 'Review checklist' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
});
