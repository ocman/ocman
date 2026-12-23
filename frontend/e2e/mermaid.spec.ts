/** e2e: the installed Mermaid renderer; unit tests mock it. */
import { test, expect, MOCK_SESSION } from './fixtures';

test('renders diagrams and shows only the source of an invalid one', async ({ mockedPage: page }) => {
  const invalid = 'flowchart LR\n  A[Unclosed';
  const text = `\`\`\`mermaid\nflowchart LR\n  A[Start here] -->|next step| B[All done]\n\`\`\`\n\n\`\`\`mermaid\n${invalid}\n\`\`\``;
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: {
    session: MOCK_SESSION,
    messages: [{ id: 'a1', sessionId: MOCK_SESSION.id, timeCreated: 2000,
      data: { role: 'assistant', finish: 'stop', time: { created: 1500, completed: 2000 } } }],
    parts: [{ id: 'p1', sessionId: MOCK_SESSION.id, messageId: 'a1', data: { type: 'text', text } }],
    totalMessages: 1,
  } }));

  await page.goto(`/session/${MOCK_SESSION.id}`);
  const diagram = page.getByRole('button', { name: 'Expand Mermaid diagram' });
  await expect(diagram).toHaveCount(1);
  for (const label of ['Start here', 'next step', 'All done']) await expect(diagram.getByText(label)).toBeVisible();
  await expect(page.locator('pre', { hasText: 'A[Unclosed' })).toBeVisible();
  // Mermaid used to leave its own error graphic at the end of the page.
  // Everything it renders carries the id we pass in.
  await expect(diagram.locator('svg[id^="oc-mermaid-"]')).toHaveCount(1);
  await expect(page.locator('[id*="oc-mermaid-"]:not(.oc-mermaid *)')).toHaveCount(0);
});
