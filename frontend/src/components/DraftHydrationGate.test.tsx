// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { trackDraftHydration } from '../lib/draftHydration';
import { DraftHydrationGate } from './DraftHydrationGate';

it('mounts draft editors only once saved drafts are known', async () => {
  let release = () => {};
  const settled = trackDraftHydration(new Promise<void>((resolve) => { release = resolve; }));
  render(<DraftHydrationGate><textarea /></DraftHydrationGate>);
  expect(screen.getByRole('status')).toHaveTextContent('Loading saved drafts…');
  expect(screen.queryByRole('textbox')).toBeNull();
  await act(async () => { release(); await settled; });
  expect(screen.getByRole('textbox')).toBeInTheDocument();
  expect(screen.queryByRole('status')).toBeNull();
});
