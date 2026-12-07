import { test, expect, MOCK_SESSION, mockStream, makeCapabilitiesWithPort } from './fixtures';

for (const width of [1280, 390]) {

  test(`background task lifecycle can be overridden at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: 800 });
    const capabilities = makeCapabilitiesWithPort();
    await page.route('/api/capabilities', route => route.fulfill({ json: {
      ...capabilities, platforms: capabilities.platforms.map(platform => ({ ...platform,
        capabilities: { ...platform.capabilities, backgroundTaskLifecycle: true, backgroundTaskStop: true },
      })),
    } }));
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
      session: { ...MOCK_SESSION, status: 'done', liveConnection: true }, messages: [], parts: [],
    } }));
    let lifecycle: 'task' | 'service' = 'task';
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/background(\\?|$)`), route => route.fulfill({ json: {
      count: 1, tasks: [{ id: 'one', description: 'Development server', lifecycle }],
    } }));
    await page.route(`**/api/session/${MOCK_SESSION.id}/background/one/lifecycle*`, route => {
      expect(route.request().method()).toBe('PUT');
      expect(route.request().postDataJSON()).toEqual({ lifecycle: lifecycle === 'task' ? 'service' : 'task' });
      lifecycle = route.request().postDataJSON().lifecycle;
      return route.fulfill({ status: 204 });
    });
    await mockStream(page, MOCK_SESSION.id, [{
      type: 'background.changed', count: 1, tasks: [{ id: 'one', description: 'Development server' }],
    }]);
    await page.goto(`/session/${MOCK_SESSION.id}`);
    await page.getByRole('button', { name: '1 background task running' }).click();
    const panel = page.getByRole('dialog', { name: 'Background tasks' });
    await panel.getByRole('button', { name: 'Mark Development server as service' }).click();
    await expect(panel.getByRole('button', { name: 'Mark Development server as task' })).toBeEnabled();
    expect(await panel.evaluate(element => element.scrollWidth)).toBeLessThanOrEqual(await panel.evaluate(element => element.clientWidth));
    const screenshot = testInfo.outputPath('background-task-service.png');
    await panel.screenshot({ path: screenshot });
    await testInfo.attach('background-task-service', { path: screenshot, contentType: 'image/png' });
    await panel.getByRole('button', { name: 'Mark Development server as task' }).click();
    await expect(panel.getByRole('button', { name: 'Mark Development server as service' })).toBeEnabled();
  });

}
