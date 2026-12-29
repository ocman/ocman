import { test, expect, MOCK_SESSION, MOCK_PROJECT, type Page } from './fixtures';
import { installChangesDemo } from './marketing-extra-fixtures';

// Layout regressions for PR rows in the changes sidebar. Browser geometry is
// the only reliable check here: jsdom does not lay out CSS.

test.use({ serviceWorkers: 'block', locale: 'en-US', timezoneId: 'UTC', colorScheme: 'dark' });

const remote = { remote: 'origin', host: 'code.example.com', type: 'forgejo', repo: 'demo/atlas-web' };
const checks = (state: 'success' | 'failure') => ({
  state,
  checks: [{ name: 'Tests and lint', state }],
});

function pr(overrides: Record<string, unknown>) {
  return {
    number: 42, title: 'Add keyboard navigation', status: 'open', body: '',
    author: 'demo-developer', url: 'https://code.example.com/demo/atlas-web/pulls/42',
    branch: 'feat/keyboard-navigation', updatedAt: '2026-10-20T14:26:00Z',
    host: remote.host, repo: remote.repo, headSha: 'abc123demo', crossFork: false,
    labels: [], assignees: [], requestedReviewers: [],
    ...overrides,
  };
}

async function openUpstreamWith(page: Page, sidebarWidth: number, prs: unknown[], ciState: 'success' | 'failure' | 'error') {
  await page.addInitScript((width) => {
    // A quiet, open stream: the session view waits for it before rendering.
    class QuietEventSource extends EventTarget {
      readonly readyState = 1;
      onopen: ((event: Event) => void) | null = null;
      constructor(readonly url: string | URL) {
        super();
        queueMicrotask(() => this.onopen?.(new Event('open')));
      }
      close() { /* No socket was opened. */ }
    }
    window.EventSource = QuietEventSource as unknown as typeof EventSource;
    localStorage.setItem('ocman:ui', JSON.stringify({ version: 7, state: {
      changesSidebarOpenTabs: ['upstream'], changesSidebarWidth: width,
      changesSidebarTabSizes: { upstream: 1 },
    } }));
  }, sidebarWidth);
  await installChangesDemo(page, MOCK_SESSION.id, MOCK_PROJECT.directory);
  await page.route('/api/sessions*', route => route.fulfill({ json: [{ ...MOCK_SESSION, liveConnection: true }] }));
  await page.route('/api/sessions/notify*', route => route.fulfill({ json: [] }));
  await page.route('/api/git/info*', route => route.fulfill({ json: { branch: 'feat/keyboard-navigation', ahead: 2, behind: 0, dirty: false } }));
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
    session: { ...MOCK_SESSION, liveConnection: true }, liveConnection: true, platform: 'opencode',
    messages: [], parts: [], totalMessages: 0, defaultAgent: 'build',
  } }));
  await page.route('/api/project/upstreams*', route => route.fulfill({ json: { upstreams: [remote] } }));
  await page.route('/api/project/prs*', route => route.fulfill({ json: { prs, pagination: { page: 1, perPage: 30, hasMore: false } } }));
  // 'error' fails the checks request, which shows the wide 'Could not load checks' badge.
  const checksRoute = (route: { fulfill: (o: object) => Promise<void> }) => ciState === 'error' ? route.fulfill({ status: 500, json: { error: 'boom' } }) : route.fulfill({ json: checks(ciState) });
  await page.route('/api/project/pr-checks*', checksRoute);
  await page.route(`/api/session/${MOCK_SESSION.id}/pull-request-checks*`, checksRoute);
  await page.goto(`/session/${MOCK_SESSION.id}`);
  // The demo fixture links a PR, so wait for the linked tab to become active
  // before switching to the repository list this spec measures.
  await expect(page.getByRole('tab', { name: 'Linked PRs', exact: true })).toHaveAttribute('aria-selected', 'true');
  await page.getByRole('tab', { name: 'PRs', exact: true }).click();
  const row = page.getByRole('tabpanel', { name: 'PRs', exact: true }).getByTestId('pr-row-42');
  await expect(row).toBeVisible({ timeout: 30_000 });
  return row;
}

type Geometry = {
  rowOverflows: boolean;
  authorTruncated: boolean;
  authorTop: number;
  badgeTop: number;
  badgeBottom: number;
  timeRight: number;
  rowRight: number;
  labelWidth: number[];
  metaWidth: number;
};

async function measure(row: ReturnType<Page['getByTestId']>): Promise<Geometry> {
  return row.evaluate((el) => {
    const q = <T extends Element = HTMLElement>(sel: string) => el.querySelector<T>(sel);
    const rect = (e: Element | null) => e!.getBoundingClientRect();
    const author = q('.oc-upstream-row-author')!;
    const badge = q('[data-pr-tone]')!;
    const time = q('.oc-upstream-row-time')!;
    // The label is a CSS module class, so match on the hashed name's fragment.
    const meta = q('.oc-upstream-row-meta')!;
    const labels = [...el.querySelectorAll('.oc-upstream-row-label')].map(l => rect(l).width);
    return {
      rowOverflows: el.scrollWidth > el.clientWidth + 1,
      authorTruncated: author.scrollWidth > author.clientWidth,
      authorTop: rect(author).top,
      badgeTop: rect(badge).top,
      badgeBottom: rect(badge).bottom,
      timeRight: rect(time).right,
      rowRight: rect(el).right,
      labelWidth: labels,
      metaWidth: rect(meta).width,
    };
  });
}

test('a long author stays on the badge line and truncates with an ellipsis', async ({ mockedPage: page }) => {
  const row = await openUpstreamWith(page, 320, [pr({ author: 'an-extremely-long-organisation-name-that-keeps-going-and-going' })], 'success');
  const g = await measure(row);
  expect(g.authorTruncated).toBe(true);
  expect(await row.locator('.oc-upstream-row-author').evaluate(e => getComputedStyle(e).textOverflow)).toBe('ellipsis');
  // Same line as the status badge, not pushed underneath it.
  expect(Math.abs(g.authorTop - g.badgeTop)).toBeLessThan(6);
  expect(g.rowOverflows).toBe(false);
});

test('a wide CI failure badge at the sidebar minimum keeps time and assignees inside the row', async ({ mockedPage: page }) => {
  const assignees = ['alice', 'bob', 'carol', 'dave'].map(login => ({ login }));
  const row = await openUpstreamWith(page, 320, [pr({ author: 'a-long-org-name-here', assignees })], 'error');
  // Measure only once the wide notice has replaced the plain status.
  await expect(row.getByText('Could not load checks')).toBeVisible({ timeout: 30_000 });
  const g = await measure(row);
  expect(g.rowOverflows).toBe(false);
  expect(g.timeRight).toBeLessThanOrEqual(g.rowRight);
});

test('forge label chips stop at half the row width', async ({ mockedPage: page }) => {
  const labels = [{ name: 'a-really-long-label-name-for-this-pull-request-row-that-goes-on', color: '0e8a16' }];
  const row = await openUpstreamWith(page, 320, [pr({ labels })], 'success');
  const g = await measure(row);
  expect(g.labelWidth.length).toBe(1);
  expect(g.labelWidth[0]).toBeLessThanOrEqual(g.metaWidth / 2 + 1);
  expect(await row.locator('.oc-upstream-row-label').evaluate(e => e.scrollWidth > e.clientWidth)).toBe(true);
});

test('sessions sharing a PR stay behind one icon and open in a popover', async ({ mockedPage: page }, testInfo) => {
  const sessions = Array.from({ length: 6 }, (_, i) => ({ platform: 'opencode', sessionId: `s${i}`, title: `Shared session ${i}`, directory: `/src/worktree-${i}` }));
  const row = await openUpstreamWith(page, 320, [pr({ sessions })], 'success');
  const g = await measure(row);
  expect(g.rowOverflows).toBe(false);
  expect(g.timeRight).toBeLessThanOrEqual(g.rowRight);
  expect(Math.abs(g.authorTop - g.badgeTop)).toBeLessThan(6);
  await row.getByRole('button', { name: '6 sessions for PR #42' }).click();
  const list = page.getByRole('dialog', { name: 'Sessions for PR #42' });
  await expect(list.getByRole('link')).toHaveCount(6);
  await expect(list.getByRole('link', { name: /Shared session 5/ })).toBeInViewport();
  await page.screenshot({ path: testInfo.outputPath('sessions.png') });
});
