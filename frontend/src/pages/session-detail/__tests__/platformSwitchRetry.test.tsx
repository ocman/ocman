// @vitest-environment jsdom
//
// A switching send can commit the switch and then fail delivery. The page
// keys the thread by platform, so adopting the new platform remounts the
// composer; the failed prompt's draft, image and error must survive that.

import { afterEach, beforeEach, expect, it, vi } from 'vitest';
vi.mock('../firstSubmission', async importOriginal => ({ ...await importOriginal<typeof import('../firstSubmission')>(), useSessionFirstSubmission: () => undefined }));
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { renderSessionPage, makeSession, makeSessionDetail, flushPromises } from './harness';

const SID = 'ocm_switch';
const fetchMock = vi.fn<typeof fetch>();
beforeEach(() => { fetchMock.mockReset(); fetchMock.mockImplementation(async () => new Response(null, { status: 404 })); vi.stubGlobal('fetch', fetchMock); localStorage.clear(); HTMLElement.prototype.scrollIntoView = vi.fn(); });
afterEach(() => { vi.unstubAllGlobals(); });

it('keeps the draft, image and delivery error when a committed switch remounts the composer', async () => {
  let platform = 'first';
  const detailFor = () => makeSessionDetail(makeSession({ id: SID, platform, directory: '/repo' }), { defaultModel: 'p/source' });
  const getSession = vi.fn(async () => detailFor());
  const handle = renderSessionPage({
    sessionId: SID,
    detail: detailFor(),
    platforms: [{ id: 'first', displayName: 'First' }, { id: 'second', displayName: 'Second' }],
    storeOverrides: { getSession },
    apiOverrides: {
      session: getSession,
      commands: async () => [],
      resolveTargets: async () => ({ candidates: [], remotes: [] }),
      prepareSession: async () => ({ platform: 'second', models: { hasProviders: true, models: [{ provider: 'provider', model: 'destination', modelName: 'Destination' }] } }),
    },
  });
  await flushPromises();
  const page = within(handle.result.container);
  const input = await waitFor(() => {
    const box = page.getByRole('textbox');
    expect(box).toBeEnabled();
    return box;
  }, { timeout: 4000 });

  fireEvent.paste(input, { clipboardData: { items: [{ type: 'image/png', getAsFile: () => new File(['image'], 'pic.png', { type: 'image/png' }) }] } });
  await page.findByRole('button', { name: 'Remove image attachment 1' });

  fireEvent.input(input, { target: { value: '/model' } });
  fireEvent.keyDown(input, { key: 'Enter' });
  fireEvent.mouseDown(await screen.findByRole('tab', { name: /second/i }), { button: 0 });
  fireEvent.click(await screen.findByText('Destination'));
  await page.findByText('Sending switches this conversation to Second.');

  fetchMock.mockImplementation(async (url) => {
    if (String(url).includes('/message')) {
      platform = 'second';
      return new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } });
    }
    return new Response(null, { status: 404 });
  });
  const composer = page.getByRole('textbox');
  fireEvent.input(composer, { target: { value: 'carry on' } });
  fireEvent.keyDown(composer, { key: 'Enter' });

  await waitFor(() => expect(getSession).toHaveBeenCalledWith(SID, expect.anything(), expect.anything(), expect.anything(), 'second', expect.anything()));
  await act(async () => { await flushPromises(10); });
  await waitFor(() => expect(page.getByRole('textbox')).not.toBe(composer));
  expect(await page.findByText('Delivery failed')).toBeInTheDocument();
  expect(page.getByRole('textbox')).toHaveValue('carry on');
  expect(page.getByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
}, 20_000);
