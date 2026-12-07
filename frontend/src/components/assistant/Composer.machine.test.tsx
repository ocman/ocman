// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '../../lib/api';
import { Composer } from './Composer';

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });
async function pickMachine(name: string) {
  fireEvent.click(await screen.findByRole('combobox', { name: 'Session machine' }));
  fireEvent.click(screen.getByRole('option', { name }));
}
const target = { remoteId: 'box', remoteName: 'Build box', platform: 'r-box:opencode', dir: '/remote/project' };

it('rejects file drops while switching machines', async () => {
  vi.spyOn(api, 'resolveTargets').mockResolvedValue({ candidates: [target], remotes: [target] });
  vi.spyOn(api, 'gitBranches').mockResolvedValue({ branches: [] });
  const upload = vi.spyOn(api, 'uploadComposerAttachment');
  let complete!: () => void;
  render(<Composer isRunning={false} newConversation directory="/local/project" sessionId="switch-test" onMachineChange={() => new Promise<void>((resolve) => { complete = resolve; })} />);
  await pickMachine('Build box');
  fireEvent.drop(screen.getByRole('textbox'), { dataTransfer: { files: [new File(['hello'], 'note.txt', { type: 'text/plain' })] } });
  expect(upload).not.toHaveBeenCalled();
  await act(async () => complete());
});
