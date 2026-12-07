import { test } from './fixtures';
test.use({ factoryBeta: true });

const epic = (id: string, goal: string, brief: string, done: number) => ({ id, status: 'open', goal, brief, initialProject: '/repo', progress: { requiredTotal: 8, requiredSucceeded: done, optionalOpen: 0 }, attempts: [] });
const epics = [
  epic('ship-1', 'Ship the thing', 'Deliver the thing end to end, including the migration and a rollback plan for every environment we run in production today.', 3),
  epic('ship-2', 'Add Docker-isolated worktrees with mise project setup', 'Run each worktree in its own container.', 6),
  epic('ship-3', 'Per-project model list', 'Fall through to the next model when quota runs out.', 1),
  epic('ship-4', 'Slack plugin', 'Mention the bot to start a session.', 8),
];

test.beforeEach(async ({ mockedPage: page }) => {
  await page.route('/api/factory/epics', (route) => route.fulfill({ json: [...epics, { ...epic('old', 'Closed epic', '', 8), status: 'closed' }] }));
  await page.route(/\/api\/factory\/epics\/[^/]+\/issues$/, (route) => route.fulfill({ json: [] }));
  await page.route('/api/factory/queue', (route) => route.fulfill({ json: [
    { id: 'ship-1.1', epicId: 'ship-1', title: 'Qualify the sandbox release on Linux and macOS', project: '/repo', state: 'running', attemptId: 'a1', session: { platform: 'opencode', id: 'sess-abc123' } },
  ] }));
});

