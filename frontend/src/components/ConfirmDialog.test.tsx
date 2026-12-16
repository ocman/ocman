// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { ConfirmProvider } from './ConfirmDialog';
import { useConfirm, type ConfirmOptions } from '../lib/useConfirm';
import { Drawer } from './Drawer';

function Harness({ options, onResult }: { options: ConfirmOptions; onResult: (ok: boolean) => void }) {
  const confirm = useConfirm();
  return <button onClick={() => void confirm(options).then(onResult)}>Ask</button>;
}

function mount(options: ConfirmOptions) {
  const results: boolean[] = [];
  render(<ConfirmProvider><Harness options={options} onResult={(ok) => results.push(ok)} /></ConfirmProvider>);
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  return results;
}

it('focuses the action for non-destructive confirmations and resolves false on Cancel or Escape', async () => {
  const results = mount({ title: 'Publish item?', confirmLabel: 'Publish', cancelLabel: 'Not now' });
  expect(screen.getByRole('button', { name: 'Publish' })).toHaveFocus();
  fireEvent.click(screen.getByRole('button', { name: 'Not now' }));
  await waitFor(() => expect(results).toEqual([false]));
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  fireEvent.keyDown(window, { key: 'Escape' });
  await waitFor(() => expect(results).toEqual([false, false]));
});

it('cancels an unanswered confirmation when a newer one opens', async () => {
  const results = mount({ title: 'First?', confirmLabel: 'First' });
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  await waitFor(() => expect(results).toEqual([false]));
  expect(screen.getAllByRole('dialog')).toHaveLength(1);
});

it('requires a provider', () => {
  function Orphan() { useConfirm(); return null; }
  expect(() => render(<Orphan />)).toThrow(/ConfirmProvider/);
});

it('keeps a confirmation opened from a portaled drawer outside inert content', async () => {
  const results: boolean[] = [];
  render(<ConfirmProvider><Drawer title="Editor" onClose={() => {}}>
    <Harness options={{ title: 'Discard edits?', confirmLabel: 'Discard' }} onResult={(ok) => results.push(ok)} />
  </Drawer></ConfirmProvider>);
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  const dialog = screen.getByRole('dialog', { name: 'Discard edits?' });
  expect(dialog.closest('[inert]')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Discard' }));
  await waitFor(() => expect(results).toEqual([true]));
  expect(screen.getByRole('dialog', { name: 'Editor' }).closest('[inert]')).toBeNull();
});

it('settles an unanswered confirmation as cancelled when its signal aborts', async () => {
  const controller = new AbortController();
  const results = mount({ title: 'Switch?', confirmLabel: 'Switch', signal: controller.signal, details: <p>Moves work</p> });
  expect(screen.getByText('Moves work')).toBeInTheDocument();
  controller.abort();
  await waitFor(() => expect(results).toEqual([false]));
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

function Pair({ signal, results }: { signal: AbortSignal; results: string[] }) {
  const confirm = useConfirm();
  return <>
    <button onClick={() => void confirm({ title: 'First?', confirmLabel: 'Go' }).then(ok => results.push(`first:${ok}`))}>First</button>
    <button onClick={() => void confirm({ title: 'Late?', confirmLabel: 'Go', signal }).then(ok => results.push(`late:${ok}`))}>Late</button>
  </>;
}

it('keeps the open confirmation when an already cancelled one is requested', async () => {
  const results: string[] = [];
  const controller = new AbortController();
  controller.abort();
  render(<ConfirmProvider><Pair signal={controller.signal} results={results} /></ConfirmProvider>);
  fireEvent.click(screen.getByRole('button', { name: 'First' }));
  fireEvent.click(screen.getByRole('button', { name: 'Late' }));
  await waitFor(() => expect(results).toEqual(['late:false']));
  expect(screen.getByRole('dialog', { name: 'First?' })).toBeInTheDocument();
});

it('removes the abort listener once a confirmation settles', async () => {
  const controller = new AbortController();
  const remove = vi.spyOn(controller.signal, 'removeEventListener');
  const results = mount({ title: 'Switch?', confirmLabel: 'Switch', signal: controller.signal });
  fireEvent.click(screen.getByRole('button', { name: 'Switch' }));
  await waitFor(() => expect(results).toEqual([true]));
  expect(remove).toHaveBeenCalledWith('abort', expect.any(Function));
});
