// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { Composer } from './Composer';
import { api } from '../../lib/api';
import { canAutomaticallyReload } from '../../lib/automaticReload';
import { getDraft, resetDraftTextsForTests } from '../../lib/composerDraft';
import { resetDraftPayloadsForTests } from '../../lib/pendingDraftPayloads';
import { installPreloadRecovery } from '../../lib/preloadRecovery';

const a = 'a'.repeat(64), b = 'b'.repeat(64), c = 'c'.repeat(64);
let stop: (() => void) | undefined;
const failImport = () => window.dispatchEvent(new Event('vite:preloadError', { cancelable: true }));
const image = () => new File(['image'], 'image.png', { type: 'image/png' });
function pasteImage() {
  fireEvent.paste(screen.getByRole('textbox'), {
    clipboardData: { items: [{ type: 'image/png', getAsFile: image }] },
  });
}
beforeEach(() => {
  sessionStorage.clear(); resetDraftTextsForTests(); resetDraftPayloadsForTests();
  vi.spyOn(api, 'commands').mockResolvedValue([]);
  vi.spyOn(api, 'capabilities').mockResolvedValue({ platforms: [] });
  vi.spyOn(api, 'resolveTargets').mockResolvedValue({ candidates: [], remotes: [] });
});
afterEach(() => { stop?.(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers(); });

it('preserves an existing-session image when a later deployment fails after earlier recovery', async () => {
  sessionStorage.setItem('ocman:preload-reloaded', '1');
  let deployed = b;
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ hash: deployed }))));
  const reload = vi.fn();
  stop = installPreloadRecovery(a, reload);
  failImport();
  await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  stop();
  deployed = c;
  stop = installPreloadRecovery(b, reload);
  render(<Composer sessionId="existing" isRunning={false} />);
  pasteImage();
  const remove = await screen.findByRole('button', { name: 'Remove image attachment 1' });
  expect(getDraft('existing')).toBe('');
  await act(async () => { failImport(); });
  expect(reload).toHaveBeenCalledTimes(1);
  expect(remove).toBeInTheDocument();
  expect(canAutomaticallyReload()).toBe(false);
  fireEvent.click(remove);
  expect(canAutomaticallyReload()).toBe(true);
});

