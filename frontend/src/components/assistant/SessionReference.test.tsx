// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { PreviewOwnerContext, PreviewSessionContext } from '../../lib/previews';
import { MarkdownContent } from './MarkdownText';
import { SkillMentionText } from './SkillMention';

const id = 'ocm_00000000-0000-4000-8000-000000000001';
const missing = 'ocm_00000000-0000-4000-8000-000000000002';
const href = `/session/${id}`;

function renderConversation(content: ReactNode, session = 'current-session') {
  return render(<QueryClientProvider client={new QueryClient()}><MemoryRouter>
    <PreviewOwnerContext.Provider value="current-machine">
      <PreviewSessionContext.Provider value={session}>{content}</PreviewSessionContext.Provider>
    </PreviewOwnerContext.Provider>
  </MemoryRouter></QueryClientProvider>);
}

afterEach(() => vi.unstubAllGlobals());

it('shows the referenced title in both user text and assistant markdown with one owner-neutral peek', async () => {
  const fetch = vi.fn(async () => Response.json({ session: { id, title: 'Find the earlier decision', remoteId: 'other-machine' } }));
  vi.stubGlobal('fetch', fetch);
  renderConversation(<>
    <SkillMentionText text={`Compare with (${id}). https://example.com/${id}`} />
    <MarkdownContent text={`See **${id}**, or \`${id}\`.\n\n\`\`\`\n${id}\n\`\`\`\n\n[Custom label](${href})`} />
  </>);
  const links = await screen.findAllByRole('link', { name: 'Find the earlier decision' });
  expect(links).toHaveLength(3);
  for (const link of links) expect(link).toHaveAttribute('href', href);
  expect(screen.getByRole('link', { name: `https://example.com/${id}` })).toHaveAttribute('href', `https://example.com/${id}`);
  expect(screen.getByRole('link', { name: 'Custom label' })).toHaveAttribute('href', href);
  expect(screen.getByText(id, { selector: 'pre code' })).toBeVisible();
  expect(fetch).toHaveBeenCalledExactlyOnceWith(`/api${href}?limit=1&offset=0&peek=1`, expect.objectContaining({ signal: expect.any(AbortSignal) }));
});

it('leaves unavailable IDs and path fragments as text', async () => {
  const fetch = vi.fn(async () => new Response('Not found', { status: 404 }));
  vi.stubGlobal('fetch', fetch);
  renderConversation(<MarkdownContent text={`${missing} /tmp/${id} ${id}.json ${id}-extra`} />);
  await waitFor(() => expect(fetch).toHaveBeenCalledOnce());
  expect(screen.getByText(`${missing} /tmp/${id} ${id}.json ${id}-extra`)).toBeVisible();
  expect(screen.queryByRole('link')).not.toBeInTheDocument();
});

it('keeps an authored session link clickable when its label is the session ID', () => {
  const fetch = vi.fn(async () => new Response('Unavailable', { status: 503 }));
  vi.stubGlobal('fetch', fetch);
  renderConversation(<MarkdownContent text={`[${id}](${href})`} />);
  expect(screen.getByRole('link', { name: id })).toHaveAttribute('href', href);
  expect(fetch).not.toHaveBeenCalled();
});

it('does not resolve bare IDs in public shares', () => {
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  renderConversation(<><SkillMentionText text={id} /><MarkdownContent text={id} /></>, '');
  expect(screen.getAllByText(id)).toHaveLength(2);
  expect(screen.queryByRole('link')).not.toBeInTheDocument();
  expect(fetch).not.toHaveBeenCalled();
});
