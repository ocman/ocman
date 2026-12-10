// @vitest-environment jsdom
import { screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fullCaps, makeSession, makeSessionDetail, renderSessionPage } from './harness';

beforeEach(() => { HTMLElement.prototype.scrollTo = vi.fn(); });

const hint = 'Launch the agent to continue.';

function renderDisconnected({ directory = '/repo', tmuxAvailable = true, liveConnectionHint = hint, readOnly = false } = {}) {
  renderSessionPage({
    sessionId: 'child', realAssistantThread: true, tmuxAvailable,
    caps: { ...fullCaps(), liveConnectionHint },
    detail: makeSessionDetail(makeSession({ id: 'child', liveConnection: false, directory, readOnly })),
  });
}

describe('launch session affordance', () => {

  it.each([
    ['without a directory (dead-button guard)', { directory: '' }],
    ['without tmux', { tmuxAvailable: false }],
    ['without a live-connection hint', { liveConnectionHint: '' }],
    ['for a read-only session', { readOnly: true }],
  ])('is not offered %s', async (_name, overrides) => {
    renderDisconnected(overrides);
    await waitFor(() => expect(screen.getByRole('textbox')).toBeDisabled());
    expect(screen.queryByRole('button', { name: 'Launch session' })).not.toBeInTheDocument();
  });

  it('explains why a read-only session cannot be continued', async () => {
    renderDisconnected({ readOnly: true });
    const composer = await screen.findByRole('textbox');
    await waitFor(() => expect(composer).toBeDisabled());
    expect(composer).toHaveAttribute('placeholder', expect.stringMatching(/read-only in Ocman/));
    expect(screen.queryByText('No live connection')).not.toBeInTheDocument();
    expect(screen.getByText('Read-only')).toBeVisible();
  });
});
