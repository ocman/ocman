// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { APIError, fetchJSON } from '../../../lib/api.requests';
import { useBackendConversationDrafts } from '../../../lib/backendConversationDrafts';
import { resetDraftTextsForTests } from '../../../lib/composerDraft';
import { useNewConversationDrafts } from '../../../lib/newConversationDrafts';
import { SessionDetail } from '..';

vi.mock('../../../lib/api.requests', async (original) => ({ ...await original<typeof import('../../../lib/api.requests')>(), fetchJSON: vi.fn() }));
vi.mock('../SessionIdentityRoute', () => ({ SessionIdentityRoute: ({ children }: { children: React.ReactNode }) => children }));
vi.mock('../SessionDetail', () => ({ SessionDetail: function Editor() {
  return <div data-testid="editor">{useLocation().search}</div>;
} }));

const id = 'ocm_492cde6e-4332-487c-883d-51bba224dba8';

beforeEach(() => {
  useNewConversationDrafts.setState({ drafts: [] });
  useBackendConversationDrafts.setState({ drafts: {}, conflicts: {}, saveErrors: {}, recovered: {}, recoveryTargets: {} });
  resetDraftTextsForTests();
});

function openLink(query = '?openDraft=1') {
  return render(<MemoryRouter initialEntries={[`/session/${id}${query}`]}>
    <Routes><Route path="/session/:id" element={<SessionDetail />} /></Routes>
  </MemoryRouter>);
}

it('opens an already started investigation as a session, not a second draft', async () => {
  vi.mocked(fetchJSON).mockResolvedValueOnce({ id, phase: 'ready' });
  openLink();
  expect(await screen.findByTestId('editor')).toBeEmptyDOMElement();
});

it.each(['discarded', 'missing'])('does not open a composer for a %s investigation', async (state) => {
  if (state === 'discarded') vi.mocked(fetchJSON).mockResolvedValueOnce({ id, phase: 'discarded' });
  else vi.mocked(fetchJSON).mockRejectedValueOnce(new APIError('not found', 404));
  openLink();
  expect(await screen.findByRole('alert')).toHaveTextContent('This investigation draft is no longer available.');
  expect(screen.queryByTestId('editor')).not.toBeInTheDocument();
});

it('allows retrying a failed draft lookup without opening the editor automatically', async () => {
  vi.mocked(fetchJSON).mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ id, phase: 'draft', metadata: { directory: '/repo' } });
  openLink();
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the investigation draft.');
  expect(screen.queryByTestId('editor')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(await screen.findByTestId('editor')).toHaveTextContent(`?dir=%2Frepo&draftId=${id}`);
});
