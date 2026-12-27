import { test, expect, MOCK_PROJECT } from './fixtures';

for (const width of [1280, 390]) {
  test(`sets the default reasoning effort inside the model list at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: width === 390 ? 640 : 844 });
    await page.route(/\/api\/sessions\/prepare/, (route) => route.fulfill({ json: {
      platform: 'opencode', liveConnection: true, defaultAgent: 'build', agents: [{ name: 'build' }], commands: [],
      models: { hasProviders: true, models: Array.from({ length: 30 }, (_, i) => ({ provider: 'openai', model: `gpt-${i}`, isAvailable: true, reasoning: ['high', 'low', 'medium', 'xhigh'] })) },
    } }));
    await page.goto(`/project/${encodeURIComponent(MOCK_PROJECT.directory)}?remoteId=local`);
    await page.getByRole('button', { name: 'Project quick settings', exact: true }).click();
    const dialog = page.getByRole('dialog', { name: 'Project quick settings' });
    const model = dialog.getByRole('combobox', { name: 'Default model', exact: true });
    await model.click();
    await dialog.getByRole('option', { name: 'openai/gpt-3', exact: true }).click();
    const levels = dialog.getByRole('radiogroup', { name: 'Reasoning level' });
    await expect(levels).toBeInViewport({ ratio: 0.95 });
    await levels.getByRole('radio', { name: 'high', exact: true }).click();
    await page.screenshot({ path: testInfo.outputPath('model-select-effort.png') });
    await dialog.getByRole('option', { name: 'openai/gpt-3', exact: true }).click();
    await expect(dialog.getByRole('listbox')).toBeHidden();
    await expect(model).toHaveText(/openai\/gpt-3\s*high/);
  });
}
