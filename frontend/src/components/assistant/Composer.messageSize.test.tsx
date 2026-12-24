// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MAX_MESSAGE_BYTES, messageBody } from '../../lib/sendRefused';
import { Composer } from './Composer';

const image = (length: number) => ({ url: 'data:image/png;base64,'.padEnd(length, 'A'), mime: 'image/png' });
const attached = (...images: { url: string; mime: string }[]) => ({ images, files: [] });

it.each([true, false])('says a message is too large and keeps the draft (queue %s)', async (ctrlKey) => {
  const onSend = vi.fn(async (message: string, images?: { url: string; mime: string }[]) => { messageBody({ message, images }); });
  render(<Composer sessionId="size" isRunning onSend={onSend} initialAttachments={attached(image(MAX_MESSAGE_BYTES / 2), image(MAX_MESSAGE_BYTES / 2))} />);
  const input = screen.getByRole('textbox');
  fireEvent.input(input, { target: { value: 'look at these' } });
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey });
  expect(await screen.findByRole('alert')).toHaveTextContent(/too large to send.*limit is 20 MB/);
  expect(onSend).toHaveBeenCalledOnce();
  expect(input).toHaveValue('look at these');
  expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();

  // Nothing was lost: with one image fewer the same draft goes through.
  fireEvent.click(screen.getAllByRole('button', { name: /remove/i })[0]);
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey });
  await waitFor(() => expect(input).toHaveValue(''));
  expect(onSend.mock.lastCall?.[1]).toHaveLength(1);
});
