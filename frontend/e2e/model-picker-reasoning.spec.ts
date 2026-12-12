import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

for (const width of [1280, 390]) {
  test(`sets reasoning from the model picker at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: 720 });
    const url = `/api/session/${MOCK_SESSION.id}`;
    await page.route(new RegExp(`${url}(\\?|$)`), (route) => route.fulfill({ json: {
      session: mockSessionWithLiveConnection(), messages: [], parts: [], defaultModel: 'anthropic/sonnet',
    } }));
    await page.route(new RegExp(`${url}/models(\\?|$)`), (route) => route.fulfill({ json: {
      hasProviders: true,
      models: [
        { provider: 'anthropic', model: 'sonnet', modelName: 'Sonnet', isAvailable: true, isFavorite: true },
        { provider: 'anthropic', model: 'opus', modelName: 'Opus', isAvailable: true, reasoning: ['high', 'max', 'low', 'medium'] },
      ],
    } }));

    await page.goto(`/session/${MOCK_SESSION.id}`);
    const composer = page.getByTestId('conversation-composer');
    await composer.getByRole('button', { name: 'Sonnet' }).click();
    const picker = page.getByRole('dialog', { name: /Select a model/ });
    await expect(picker.getByRole('tab').first()).toHaveAccessibleName('Favorites');
    await expect(picker.getByRole('combobox')).toBeFocused();
    const pickerBox = (await picker.boundingBox())!;
    expect(pickerBox.x + pickerBox.width).toBeLessThanOrEqual(width);
    const levels = picker.getByRole('radiogroup', { name: 'Reasoning level' });
    await expect(levels).toBeHidden();

    // First click arms Opus and shows its levels below the list.
    const opus = picker.getByRole('option', { name: 'Opus anthropic' });
    await opus.click();
    await expect(levels.getByRole('radio')).toHaveText(['default', 'low', 'medium', 'high', 'max']);
    await expect(levels.getByRole('radio', { name: 'default', checked: true })).toBeVisible();
    await expect(picker.getByRole('combobox')).toBeFocused();
    const list = picker.getByRole('listbox');
    expect(await list.evaluate(el => el.scrollWidth - el.clientWidth)).toBe(0);
    const listBox = (await list.boundingBox())!;
    const levelsBox = (await levels.boundingBox())!;
    expect(levelsBox.y).toBeGreaterThanOrEqual(listBox.y + listBox.height - 1);
    await levels.getByRole('radio', { name: 'high' }).click();
    await picker.screenshot({ path: testInfo.outputPath('model-picker-reasoning.png'), animations: 'disabled' });
    await expect(picker).toBeVisible();

    // Second click uses it with the chosen level.
    await opus.click();
    await expect(picker).toBeHidden();
    await expect(composer.getByRole('button', { name: 'Opus' })).toBeVisible();

    // Reopening starts on the current level; arrows step it and Enter on a level applies it.
    await composer.getByRole('button', { name: 'high', exact: true }).click();
    await expect(levels.getByRole('radio', { name: 'high', checked: true })).toBeVisible();
    await expect(picker.getByRole('combobox')).toBeFocused();
    await page.keyboard.press('ArrowRight');
    await expect(levels.getByRole('radio', { name: 'max', checked: true })).toBeVisible();
    await levels.getByRole('radio', { name: 'max' }).focus();
    await page.keyboard.press('ArrowLeft');
    await page.keyboard.press('ArrowLeft');
    await page.keyboard.press('ArrowLeft');
    await page.keyboard.press('ArrowLeft');
    await expect(levels.getByRole('radio', { name: 'default' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(picker).toBeHidden();
    await composer.getByRole('button', { name: 'Opus' }).click();
    await expect(levels.getByRole('radio', { name: 'default', checked: true })).toBeVisible();
  });
}
