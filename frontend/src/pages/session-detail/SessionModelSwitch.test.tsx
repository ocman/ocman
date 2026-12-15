// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import { postJSON } from '../../lib/api';
import { SessionComposerSlot } from './SessionComposerSlot';

vi.mock('../../lib/useCapabilities', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/useCapabilities')>(), useMachinePlatforms: () => ['first', 'second'].map(id => ({ id, displayName: id, available: true, capabilities: { composer: true } })) }));
vi.mock('./firstSubmission', () => ({ useSessionFirstSubmission: () => undefined }));
vi.mock('./FirstSubmissionNotice', () => ({ FirstSubmissionNotice: () => null }));
vi.mock('../../lib/api', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/api')>(), postJSON: vi.fn().mockResolvedValue({}) }));
vi.mock('../../components/assistant/Composer', () => ({ Composer: ({ modelPicker, onModelChange, onModelPickerRequest }: { modelPicker?: { tabs: { items: { value: string }[] } }; onModelChange: (m: string) => void; onModelPickerRequest?: (query: string) => boolean }) =>
  <>
    {onModelPickerRequest && <button onClick={() => onModelPickerRequest('')}>Choose model</button>}
    {modelPicker?.tabs.items.map(item => <button key={item.value} onClick={() => onModelChange(`${item.value}:provider/model`)}>{item.value}</button>)}
  </> }));

it('offers another platform in an existing conversation and applies its model after switching', async () => {
  const pick = vi.fn();
  render(<MemoryRouter><SessionComposerSlot sessionId="ocm_example" platformId="first" directory="/repo" firstUnreadMessageId={null} onJumpToUnread={vi.fn()}
    composer={{ isRunning: false, onModelChange: pick, onSend: vi.fn() }} /></MemoryRouter>);
  // Connection catalogs stay off the cold load until the picker is requested.
  expect(screen.queryByText('second')).not.toBeInTheDocument();
  fireEvent.click(screen.getByText('Choose model'));
  fireEvent.click(await screen.findByText('second'));
  await waitFor(() => expect(pick).toHaveBeenCalledWith('provider/model'));
  expect(postJSON).toHaveBeenCalledWith('/api/session/ocm_example/switch-platform?platform=first', { platform: 'second' });
});
