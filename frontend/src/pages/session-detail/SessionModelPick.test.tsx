// @vitest-environment jsdom
import { act, render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import type { ComposerProps } from '../../components/assistant/composerTypes';
import { ConfirmProvider } from '../../components/ConfirmDialog';
import { SessionModelComposer } from './SessionModelComposer';

const seen: { props?: ComposerProps } = {};
vi.mock('../../components/assistant/Composer', () => ({ Composer: (props: ComposerProps) => { seen.props = props; return null; } }));
vi.mock('../../lib/useCapabilities', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/useCapabilities')>(),
  useMachinePlatforms: () => ['first', 'second'].map(id => ({ id, displayName: id, available: true, capabilities: { composer: true, handoff: { supported: true } } })) }));

it('applies a destination model and its effort picked in one tick', () => {
  const reasoning = vi.fn();
  render(<ConfirmProvider><MemoryRouter>
    <SessionModelComposer sessionId="ocm_pick" platform="first" directory="/repo" owner="local"
      composer={{ sessionId: 'ocm_pick', isRunning: false, onReasoningChange: reasoning, selectedModel: 'p/source', selectedReasoning: '' }} />
  </MemoryRouter></ConfirmProvider>);
  act(() => {
    const props = seen.props!;
    props.sessionPicker!.select('provider/destination', 'second');
    props.onReasoningChange!('high');
  });
  expect(reasoning).not.toHaveBeenCalled();
  expect(seen.props!.selectedModel).toBe('provider/destination');
  expect(seen.props!.selectedReasoning).toBe('high');
});
