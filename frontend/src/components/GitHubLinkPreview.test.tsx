// @vitest-environment jsdom

import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi, afterEach, beforeEach } from 'vitest';
import type { PreviewResult } from '../lib/previews';

function jsonResponse(body: unknown, ok = true, status = 200) {
  return { ok, status, json: async () => body } as Response;
}

const github = { id: 'github', name: 'GitHub', hosts: ['github.com'], configured: true, source: 'public', token: true, oauth: false, accounts: [] };
let providersStatus = 200;
let previews: PreviewResult[] = [];
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(async () => {
  vi.resetModules();
  providersStatus = 200;
  fetchMock = vi.fn().mockImplementation((url: string) => {
    if (url === '/api/settings/link-preview-rules') return Promise.resolve(jsonResponse({ rules: [] }));
    if (url.startsWith('/api/previews/providers')) {
      return Promise.resolve(providersStatus === 200 ? jsonResponse({ providers: [github], rules: [] }) : jsonResponse({}, false, providersStatus));
    }
    if (url.startsWith('/api/previews/resolve')) return Promise.resolve(jsonResponse({ previews }));
    return Promise.resolve(jsonResponse({}, false, 404));
  });
  vi.stubGlobal('fetch', fetchMock);
  const { useUiStore } = await import('../lib/uiStore');
  useUiStore.setState({ showLinkPreviewCards: true });
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const resolveCalls = () => fetchMock.mock.calls.filter(([u]) => String(u).startsWith('/api/previews/resolve'));

const pr: PreviewResult = {
  provider: 'github', kind: 'pr', id: 'o/r#1', url: 'https://github.com/o/r/pull/1',
  title: 'Shared PR', status: 'Merged', icon: 'bi-git', meta: ['ann'], state: 'ok',
};

it.each(['Merged', 'Closed'])('shows %s instead of passing CI before a user-message link label', async (state) => {
  const { useUiStore } = await import('../lib/uiStore');
  useUiStore.setState({ showLinkPreviewCards: false });
  previews = [{ ...pr, status: state, checks: { state: 'success', checks: [] } }];
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  const { SkillMentionText } = await import('./assistant/SkillMention');
  const text = `See (${pr.url}#checks).`;
  render(<LinkPreviewStrip text={text}><SkillMentionText text={text} /></LinkPreviewStrip>);
  const status = await screen.findByRole('img', { name: `PR status: ${state}` });
  const link = screen.getByRole('link');
  expect(link).toHaveAttribute('href', `${pr.url}#checks`);
  expect(link.firstChild?.contains(status)).toBe(true);
  expect(link.lastChild?.textContent).toBe(`${pr.url}#checks`);
  expect(screen.queryByTestId('gh-preview-strip')).not.toBeInTheDocument();
  act(() => useUiStore.getState().setShowLinkPreviewCards(true));
  expect(screen.getByTestId('provider-preview-card')).toBeInTheDocument();
});

it.each([
  { text: `\`\`\`\n${pr.url}\n\`\`\``, destination: pr.url! },
  { text: `[Changed files](${pr.url}/files#diff-1)`, destination: `${pr.url}/files#diff-1` },
])('shows exactly one link with PR status for $text', async ({ text, destination }) => {
  const { useUiStore } = await import('../lib/uiStore');
  useUiStore.setState({ showLinkPreviewCards: false });
  previews = [{ ...pr, checks: { state: 'success', checks: [] } }];
  const { MarkdownText } = await import('./assistant/MarkdownText');
  render(<MarkdownText text={text} />);
  const status = await screen.findByRole('img', { name: 'PR status: Merged' });
  expect(status.closest('a')).toHaveAttribute('href', destination);
  expect(screen.getAllByRole('link')).toHaveLength(1);
});

it('shows GitLab merge request lifecycle state without loading PR checks', async () => {
  const { useUiStore } = await import('../lib/uiStore');
  useUiStore.setState({ showLinkPreviewCards: false });
  const url = 'https://gitlab.example/o/r/-/merge_requests/1';
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  fetchMock.mockImplementation((input: string) => input.startsWith('/api/previews/providers')
    ? Promise.resolve(jsonResponse({ providers: [{ ...github, id: 'gitlab:gitlab.example', hosts: ['gitlab.example'] }], rules: [] }))
    : originalFetch(input));
  previews = [{ ...pr, provider: 'gitlab:gitlab.example', id: 'o/r!1', url, status: 'Open', headSha: 'abc123' }];
  const { MarkdownText } = await import('./assistant/MarkdownText');
  render(<MarkdownText text={url} />);

  expect(await screen.findByRole('img', { name: 'PR status: Open' })).toBeVisible();
  expect(resolveCalls()).toHaveLength(1);
});

it.each([
  { status: 'Open', state: 'pending', running: true, mergeable: null, approved: false, label: 'PR status: Open, Checks running' },
  { status: 'Open', state: 'failure', running: false, mergeable: false, approved: true, label: 'PR status: Open, Some checks failed, Not mergeable, Approved' },
  { status: 'Open', state: 'failure', running: true, mergeable: null, approved: false, label: 'PR status: Open, Checks running, Some checks failed' },
  { status: 'Draft', state: 'success', running: false, mergeable: false, approved: false, label: 'PR status: Draft, Not mergeable' },
])('shows $label when CI is $state', async ({ status, state, running, mergeable, approved, label }) => {
  const { useUiStore } = await import('../lib/uiStore');
  useUiStore.setState({ showLinkPreviewCards: false });
  const pull = { ...pr, status, headSha: 'abc123' };
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  fetchMock.mockImplementation((url: string, init?: RequestInit) => {
    if (!url.startsWith('/api/previews/resolve')) return originalFetch(url);
    const body = JSON.parse(String(init?.body));
    const resolve = (req: typeof body) => ({ previews: [req.checksSha
      ? { ...pull, checks: { state, checks: [{ name: 'lint', state }, ...(running ? [{ name: 'build', state: 'pending' }] : [])] } }
      : req.prStatus ? { ...pull, prStatus: { mergeable, approved } }
        : pull] });
    return Promise.resolve(jsonResponse(body.requests ? { results: body.requests.map(resolve) } : resolve(body)));
  });
  const { MarkdownText } = await import('./assistant/MarkdownText');
  render(<MarkdownText text={pull.url!} />);
  expect(await screen.findByRole('img', { name: label })).toBeVisible();
});

it('renders public forge links as normalized cards without any connected provider', async () => {
  previews = [pr];
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="look at https://github.com/o/r/pull/1 please" />);
  const card = await screen.findByRole('link', { name: /o\/r#1 Shared PR/ });
  expect(card).toHaveAttribute('href', 'https://github.com/o/r/pull/1');
  expect(card).toHaveClass('gh-preview--merged');
  expect(card).toHaveTextContent('Merged · ann');
  expect(screen.queryByRole('status')).toBeNull();
});

it('updates older cards when a later message resolves the same PR as merged', async () => {
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  const conversation = (later: boolean) => <>
    <LinkPreviewStrip text={`CI is pending on ${pr.url}`} />
    {later && <LinkPreviewStrip text={`${pr.url} has now merged`} />}
  </>;
  previews = [{ ...pr, status: 'Open' }];
  const { rerender } = render(conversation(false));
  const first = await screen.findByRole('link', { name: /Shared PR/ });
  expect(first).toHaveTextContent('Open');

  previews = [pr];
  rerender(conversation(true));
  await waitFor(() => expect(screen.getAllByText('Merged', { exact: true })).toHaveLength(2));
  expect(first).toHaveTextContent('Merged');
});

it('refreshes a merged preview on demand without refreshing other PRs', async () => {
  const other = { ...pr, id: 'o/r#2', title: 'Other PR', url: 'https://github.com/o/r/pull/2' };
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  fetchMock.mockImplementation((url: string, init: { body: string }) => {
    if (!url.startsWith('/api/previews/resolve')) return originalFetch(url);
    const body = JSON.parse(init.body);
    const resolve = (req: typeof body) => ({ previews: req.checksSha
      ? [{ state: 'ok', checks: { state: 'success', checks: [] } }]
      : req.prStatus ? [{ state: 'ok', prStatus: { mergeable: null, approved: true } }]
      : req.render ? [pr, other] : [{ ...pr, title: 'Refreshed PR', headSha: 'abc123' }] });
    return Promise.resolve(jsonResponse(body.requests ? { results: body.requests.map(resolve) } : resolve(body)));
  });
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text={`${pr.url} ${other.url}`} />);
  const [refresh] = await screen.findAllByRole('button', { name: 'Refresh preview' });
  expect(resolveCalls()).toHaveLength(1);
  fireEvent.click(refresh);
  expect(await screen.findByRole('link', { name: /Refreshed PR/ })).toBeInTheDocument();
  expect(await screen.findByLabelText('All checks passed')).toBeInTheDocument();
  expect(screen.getByRole('link', { name: /Other PR/ })).toBeInTheDocument();
  const requests = resolveCalls().slice(1).flatMap(([, { body }]) => JSON.parse(body).requests ?? [JSON.parse(body)]);
  expect(requests).toContainEqual({ text: pr.url, refresh: true });
  expect(requests.every((request) => request.text === pr.url)).toBe(true);
});

it('updates a manually refreshed open PR when live checks and review status settle', async () => {
  vi.useFakeTimers();
  const open = { ...pr, status: 'Open', headSha: 'abc123abc' };
  let checks = 'success';
  let mergeable: boolean | null = true;
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  fetchMock.mockImplementation((url: string, init: { body: string }) => {
    if (!url.startsWith('/api/previews/resolve')) return originalFetch(url);
    const body = JSON.parse(init.body);
    const resolve = (req: typeof body) => ({ previews: req.checksSha
      ? [{ state: 'ok', checks: { state: checks, checks: [{ name: 'build', state: checks }] } }]
      : req.prStatus ? [{ state: 'ok', prStatus: { mergeable, approved: mergeable } }]
      : [open] });
    return Promise.resolve(jsonResponse(body.requests ? { results: body.requests.map(resolve) } : resolve(body)));
  });
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text={open.url!} />);
  await act(async () => vi.advanceTimersByTimeAsync(500));
  await act(async () => vi.advanceTimersByTimeAsync(10));
  expect(screen.getByLabelText('All checks passed')).toBeInTheDocument();
  expect(screen.getByText('Approved')).toBeInTheDocument();
  expect(screen.getByRole('img', { name: 'PR status: Open, Approved' })).toBeVisible();

  checks = 'pending';
  mergeable = null;
  fireEvent.click(screen.getByRole('button', { name: 'Refresh preview' }));
  await act(async () => vi.advanceTimersByTimeAsync(500));
  expect(screen.getByLabelText('Checks running')).toBeInTheDocument();
  expect(screen.queryByText('Approved')).not.toBeInTheDocument();

  checks = 'success';
  mergeable = false;
  await act(async () => vi.advanceTimersByTimeAsync(16_000));
  await act(async () => vi.advanceTimersByTimeAsync(10));
  expect(screen.getByLabelText('All checks passed')).toBeInTheDocument();
  expect(screen.getByText('Not mergeable')).toBeInTheDocument();
});

it('reserves one card per distinct previewable link until the results arrive', async () => {
  const second = { ...pr, id: 'o/r#2', title: 'Second PR', url: 'https://github.com/o/r/pull/2' };
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  let finish!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => { finish = resolve; });
  fetchMock.mockImplementation((url: string) => url.startsWith('/api/previews/resolve') ? pending : originalFetch(url));
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text={`${pr.url} ${second.url} ${pr.url} https://example.com/article`} />);

  expect(await screen.findAllByTestId('link-preview-skeleton')).toHaveLength(2);
  expect(screen.queryByRole('link')).toBeNull();
  await act(async () => finish(jsonResponse({ previews: [pr, second] })));
  expect(await screen.findByRole('link', { name: /Second PR/ })).toBeInTheDocument();
  expect(screen.getAllByRole('link')).toHaveLength(2);
  expect(screen.queryByTestId('link-preview-skeleton')).toBeNull();
});

it('removes the placeholder when a candidate produces no preview', async () => {
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  let finish!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => { finish = resolve; });
  fetchMock.mockImplementation((url: string) => url.startsWith('/api/previews/resolve') ? pending : originalFetch(url));
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="https://github.com/o/r" />);

  expect(await screen.findByTestId('link-preview-skeleton')).toBeInTheDocument();
  await act(async () => finish(jsonResponse({ previews: [] })));
  await waitFor(() => expect(screen.queryByTestId('gh-preview-strip')).toBeNull());
});

it('still resolves public links when private-preview access is refused', async () => {
  providersStatus = 403;
  previews = [{ ...pr, status: 'Open' }];
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="https://github.com/o/r/pull/1" />);
  expect(await screen.findByRole('link', { name: /Shared PR/ })).toHaveClass('gh-preview--open');
});

it('explains how to preview a private forge link, without a connect flow', async () => {
  previews = [{ ...pr, title: undefined, state: 'connect' }];
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="https://github.com/o/r/pull/1" />);
  expect(await screen.findByText(/GitHub: Private. Add a token under Settings/)).toBeInTheDocument();
  expect(screen.getByRole('link', { name: 'o/r#1' })).toHaveAttribute('href', pr.url);
  expect(screen.queryByRole('button')).toBeNull();
});

it('never sends links on hosts without a configured provider', async () => {
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="https://gitlab.example.com/a/b/-/issues/1 https://linear.app/x/issue/ENG-1" />);
  await waitFor(() => expect(fetchMock.mock.calls.some(([u]) => String(u).startsWith('/api/previews/providers'))).toBe(true));
  await new Promise((r) => setTimeout(r, 0));
  expect(resolveCalls()).toHaveLength(0);
});

it('skips resolving text without links when nothing is configured', async () => {
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  const { container } = render(<LinkPreviewStrip text="no links here" />);
  await waitFor(() => expect(fetchMock.mock.calls.some(([u]) => String(u).startsWith('/api/previews/providers'))).toBe(true));
  await new Promise((r) => setTimeout(r, 0));
  expect(resolveCalls()).toHaveLength(0);
  expect(container).toBeEmptyDOMElement();
});

it('shows configured text matches as link cards', async () => {
  fetchMock.mockImplementation((url: string) => {
    if (url === '/api/settings/link-preview-rules') return Promise.resolve(jsonResponse({ rules: [
      { pattern: 'ABC-\\d+', replacement: 'https://tracker.example.com/issues/$&' },
    ] }));
    return Promise.resolve(jsonResponse({ providers: [] }));
  });
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="Look at ABC-42 and ABC-42" />);
  expect(await screen.findByRole('link', { name: /ABC-42/ })).toHaveAttribute('href', 'https://tracker.example.com/issues/ABC-42');
  expect(screen.getAllByRole('link')).toHaveLength(1);
});

it('refreshes the PR head before fetching fresh checks for the new commit', async () => {
  let head = 'abc123';
  const originalFetch = fetchMock.getMockImplementation() as (url: string) => Promise<Response>;
  fetchMock.mockImplementation((url: string, init?: { body?: string }) => {
    if (!url.startsWith('/api/previews/resolve')) return originalFetch(url);
    const body = JSON.parse(init?.body ?? '{}');
    const resolve = (one: typeof body) => {
      if (one.checksSha) {
        const state = one.checksSha === 'def456' && one.refreshChecks ? 'failure' : 'success';
        return { previews: [{ state: 'ok', checks: { state, checks: [{ name: 'build', state }] } }] };
      }
      if (one.prStatus) return { previews: [{ state: 'ok', prStatus: { mergeable: true, approved: false } }] };
      return { previews: [{ ...pr, status: 'Open', headSha: one.refresh ? head : 'abc123' }] };
    };
    return Promise.resolve(jsonResponse(body.requests ? { results: body.requests.map(resolve) } : resolve(body)));
  });
  const { clearPRChecksCache } = await import('../lib/prChecksCache');
  clearPRChecksCache();
  const { LinkPreviewStrip } = await import('./GitHubLinkPreview');
  render(<LinkPreviewStrip text="https://github.com/o/r/pull/1" />);
  await screen.findByLabelText('All checks passed');
  head = 'def456';
  await act(async () => clearPRChecksCache());
  expect(await screen.findByLabelText('Some checks failed')).toBeInTheDocument();
  expect(resolveCalls().some(([, init]) => {
    const body = JSON.parse(init.body);
    return (body.requests ?? [body]).some((one: typeof body) => one.checksSha === 'def456' && one.refreshChecks === true);
  })).toBe(true);
});
