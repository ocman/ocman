import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection, mockStream } from './fixtures';

test('a suggested prompt is offered in the empty composer and Tab accepts it', async ({ mockedPage: page }) => {
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({
    json: { session: mockSessionWithLiveConnection(), messages: [], parts: [], totalMessages: 0, defaultAgent: 'build', defaultModel: '' },
  }));
  const text = 'run the tests and fix anything that fails';
  await mockStream(page, MOCK_SESSION.id, [{ type: 'prompt.suggested', text }]);
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const input = page.getByRole('textbox', { name: 'Message', exact: true });
  await expect(input).toHaveAttribute('placeholder', text);
  await expect(input).toHaveAccessibleDescription(`Use suggested prompt: ${text}`);
  const button = page.getByRole('button', { name: `Use suggested prompt: ${text}` });
  await expect(button).toBeInViewport({ ratio: 1 });
  if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/desktop.png` });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(button).toBeInViewport({ ratio: 1 });
  if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/phone.png` });
  await input.focus();
  await page.keyboard.press('Tab');
  await expect(input).toHaveValue(text);
  await expect(button).toBeHidden();
});
