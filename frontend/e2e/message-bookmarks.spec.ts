import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('a bookmark jumps away from the followed tail after opening the session from the sidebar', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const messages = Array.from({ length: 20 }, (_, i) => ({
    id: `message-${i}`, sessionId: MOCK_SESSION.id, timeCreated: i + 1, data: { role: 'user' },
  }));
  const parts = messages.map(({ id }, i) => ({
    id: `part-${i}`, sessionId: MOCK_SESSION.id, messageId: id,
    data: { type: 'text', text: i === 0 ? 'Bookmarked conversation start' : `Later message ${i}` },
  }));
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({
    json: { session: MOCK_SESSION, messages, parts, totalMessages: messages.length },
  }));
  await page.addInitScript(({ sessionId, messageId }) => {
    localStorage.setItem(`ocman:message-bookmarks:${sessionId}`, JSON.stringify([
      { id: messageId, sessionId, role: 'User', preview: 'Saved starting point\nSecond line\nThird line\nFourth line', timeCreated: 1 },
    ]));
  }, { sessionId: MOCK_SESSION.id, messageId: messages[0].id });

  await page.goto(`/session/${MOCK_SESSION_2.id}`);
  await page.getByTestId('session-sidebar').getByRole('button', { name: /Fix the login bug/ }).click();
  await expect(page).toHaveURL(new RegExp(`/session/${MOCK_SESSION.id}(\\?|$)`));
  await page.getByRole('tab', { name: 'Bookmarks', exact: true }).click();
  const row = page.getByRole('button', { name: /Saved starting point/ });
  const preview = row.getByText(/^Saved starting point/);
  const renderedLines = () => preview.evaluate((el) =>
    el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight));
  expect(await row.evaluate((el) => el.offsetWidth)).toBe(await row.evaluate((el) => el.parentElement!.clientWidth));
  expect(await renderedLines()).toBeCloseTo(2, 1);
  await row.click();
  expect(await renderedLines()).toBeCloseTo(4, 1);
  const viewport = page.getByTestId('conversation-viewport');
  const target = viewport.getByText('Bookmarked conversation start', { exact: true });
  await expect(viewport.getByText('Later message 19', { exact: true })).toBeInViewport();
  await expect(target).toBeAttached();
  await expect(target).not.toBeInViewport();
  await page.getByRole('button', { name: 'Go to bookmark', exact: true }).click();
  const returnToTail = page.getByRole('button', { name: 'Scroll to bottom', exact: true });
  await expect(returnToTail).toBeVisible();
  await expect(target).toBeInViewport();
  await returnToTail.click();
  await expect(viewport.getByText('Later message 19', { exact: true })).toBeInViewport();
});
