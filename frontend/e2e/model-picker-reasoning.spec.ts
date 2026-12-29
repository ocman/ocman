import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

for (const width of [1280, 390]) {
  test(`sets reasoning from the model picker at ${width}px`, async ({ mockedPage: page, browserName }, testInfo) => {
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
    // Phones reach the picker through the settings sheet.
    const openFromSheet = async (model: string) => {
      await composer.getByRole('button', { name: `Session settings: ${model}` }).click();
      await page.getByRole('dialog', { name: 'Session settings' }).getByRole('button', { name: /^Model:/ }).click();
    };
    if (width === 390) await openFromSheet('Sonnet');
    else await composer.getByRole('button', { name: 'Sonnet' }).click();
    const picker = page.getByRole('dialog', { name: /Select a model/ });
    if (width === 390) {
      const list = picker.getByRole('listbox');
      const search = picker.getByRole('combobox', { name: /Select a model/ });
      await expect(list).toBeFocused();
      const source = picker.getByRole('combobox', { name: 'Model platforms' });
      await source.selectOption({ label: 'Favorites' });
      await expect(list.getByRole('option')).toHaveCount(1);
      await source.selectOption({ label: 'All platforms' });

      await search.click();
      await search.fill('opus');
      await expect(search).toBeFocused();
      await page.setViewportSize({ width, height: 360 });
      const opus = list.getByRole('option', { name: 'Opus anthropic' });
      await expect(opus).toBeInViewport();
      await opus.click();
      await expect(list).toBeFocused();
      await picker.getByRole('radio', { name: 'high' }).click();
      await picker.screenshot({ path: testInfo.outputPath('model-picker-reasoning.png'), animations: 'disabled' });
      await picker.getByRole('button', { name: 'Use Opus' }).click();
      await expect(picker).toBeHidden();
      await openFromSheet('Opus, high');
      await picker.getByRole('button', { name: 'Close model picker' }).click();
      await expect(picker).toBeHidden();
      return;
    }
    await expect(picker.getByRole('tab').first()).toHaveAccessibleName('Favorites');
    const search = picker.getByRole('combobox');
    await expect(search).toBeFocused();
    await page.keyboard.press('Shift+Tab');
    const all = picker.getByRole('tab', { name: 'All' });
    await expect(all).toBeFocused();
    await page.keyboard.press('ArrowUp');
    const favorites = picker.getByRole('tab', { name: 'Favorites' });
    await expect(favorites).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(favorites).toHaveAttribute('aria-selected', 'true');
    await page.keyboard.press('Tab');
    await expect(search).toBeFocused();
    const searchRow = search.locator('..');
    await expect(searchRow).toHaveCSS('border-bottom-color', 'rgb(137, 180, 250)');
    await expect(searchRow.locator('.oc-cmd-search-icon')).toHaveCSS('color', 'rgb(137, 180, 250)');
    await expect(search).toHaveCSS('outline-style', 'none');
    await page.emulateMedia({ forcedColors: 'active' });
    await expect(searchRow).toHaveCSS('outline-style', 'solid');
    await page.emulateMedia({ forcedColors: 'none' });
    await expect(searchRow).toHaveCSS('outline-style', 'none');
    await page.keyboard.press('Alt+ArrowDown');
    await expect(all).toHaveAttribute('aria-selected', 'true');
    await expect(search).toBeFocused();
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
    await expect(search).toBeFocused();
    // Safari's default keyboard preference requires Option+Tab to reach buttons.
    const tabKey = browserName === 'webkit' ? 'Alt+Tab' : 'Tab';
    await page.keyboard.press(tabKey);
    await expect(picker.getByRole('button', { name: 'Favorite Opus' })).toBeFocused();
    await page.keyboard.press(tabKey);
    await expect(levels.getByRole('radio', { name: 'high' })).toBeFocused();
    await page.keyboard.press('ArrowRight');
    await expect(levels.getByRole('radio', { name: 'max', checked: true })).toBeVisible();
    await expect(levels.getByRole('radio', { name: 'max' })).toBeFocused();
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
