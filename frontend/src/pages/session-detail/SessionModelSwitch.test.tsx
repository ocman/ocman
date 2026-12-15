// @vitest-environment jsdom
import { createRef } from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import type { ComposerHandle } from '../../components/assistant/Composer';
import { postJSON } from '../../lib/api';
import { SessionComposerSlot } from './SessionComposerSlot';

vi.mock('../../lib/useCapabilities', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/useCapabilities')>(), useMachinePlatforms: () => ['first', 'second'].map(id => ({ id, displayName: id, available: true, capabilities: { composer: true } })) }));
vi.mock('./firstSubmission', () => ({ useSessionFirstSubmission: () => undefined }));
vi.mock('./FirstSubmissionNotice', () => ({ FirstSubmissionNotice: () => null }));
vi.mock('../../lib/api', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/api')>(), postJSON: vi.fn(), api: {
  commands: async () => [], capabilities: async () => ({ platforms: [] }), resolveTargets: async () => ({ candidates: [], remotes: [] }),
  prepareSession: async () => ({ platform: 'second', models: { hasProviders: true, models: [{ provider: 'provider', model: 'destination', modelName: 'Destination' }] } }),
} }));

function setup() {
  HTMLElement.prototype.scrollIntoView = vi.fn();
  const ref = createRef<ComposerHandle>();
  const pick = vi.fn();
  render(<MemoryRouter><SessionComposerSlot sessionId="ocm_example" platformId="first" directory="/repo" firstUnreadMessageId={null} onJumpToUnread={vi.fn()}
    composer={{ composerRef: ref, sessionId: 'ocm_example', models: ['p/source'], isRunning: false, onModelChange: pick, onSend: vi.fn() }} /></MemoryRouter>);
  return { pick, open: (query = '') => act(() => ref.current!.openModelPicker(query)) };
}

it('preserves a staged image across the first picker request and dismissal', async () => {
  const { open } = setup();
  fireEvent.paste(screen.getByRole('textbox'), { clipboardData: { items: [{ type: 'image/png', getAsFile: () => new File(['image'], 'pic.png', { type: 'image/png' }) }] } });
  const image = await screen.findByRole('button', { name: 'Remove image attachment 1' });
  open('partial');
  const input = await screen.findByDisplayValue('partial');
  fireEvent.keyDown(input, { key: 'Escape' });
  await waitFor(() => expect(input).not.toBeInTheDocument());
  expect(image).toBeInTheDocument();
});

it('leaves the composer usable after a rejected switch and accepts a retry', async () => {
  const { pick, open } = setup();
  vi.mocked(postJSON).mockRejectedValueOnce(new Error('Queue unavailable')).mockResolvedValueOnce({});
  async function choose() {
    open();
    fireEvent.mouseDown(await screen.findByRole('tab', { name: /second/ }), { button: 0 });
    fireEvent.click(await screen.findByText('Destination'));
  }
  await choose();
  await screen.findByText('Queue unavailable');
  expect(pick).not.toHaveBeenCalled();
  expect(screen.getByRole('textbox')).toBeEnabled();
  await choose();
  await waitFor(() => expect(pick).toHaveBeenCalledWith('provider/destination'));
  expect(postJSON).toHaveBeenCalledWith('/api/session/ocm_example/switch-platform?platform=first', { platform: 'second' });
});
