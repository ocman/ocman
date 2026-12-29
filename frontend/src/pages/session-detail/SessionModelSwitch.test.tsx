// @vitest-environment jsdom
import { createRef } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import type { ComposerHandle } from '../../components/assistant/Composer';
import { SessionComposerSlot } from './SessionComposerSlot';
import { ConfirmProvider } from '../../components/ConfirmDialog';
import { keepRetry } from './switchRecovery';
import { resetDraftTextsForTests } from '../../lib/composerDraft';

vi.mock('../../lib/useCapabilities', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/useCapabilities')>(), useMachinePlatforms: () => ['first', 'second'].map(id => ({ id, displayName: id === 'second' ? 'Second' : 'First', available: true, capabilities: { composer: true, handoff: { supported: true, queueSwitch: true } } })) }));
vi.mock('./firstSubmission', () => ({ useSessionFirstSubmission: () => undefined }));
vi.mock('./FirstSubmissionNotice', () => ({ FirstSubmissionNotice: () => null }));
vi.mock('../../lib/api', async importOriginal => ({ ...await importOriginal<typeof import('../../lib/api')>(), postJSON: vi.fn(), api: {
  commands: async () => [], capabilities: async () => ({ platforms: [] }), resolveTargets: async () => ({ candidates: [], remotes: [] }),
  prepareSession: async () => ({ platform: 'second', models: { hasProviders: true, models: [{ provider: 'provider', model: 'destination', modelName: 'Destination' }] } }),
} }));

const fetchMock = vi.fn<typeof fetch>();
// The draft database starts empty per test. Drafts still in memory would be reset by a late write, dropping newer text.
beforeEach(() => { resetDraftTextsForTests(); fetchMock.mockReset(); vi.stubGlobal('fetch', fetchMock); localStorage.clear(); });
afterEach(() => { vi.unstubAllGlobals(); });

function Location() {
  const location = useLocation();
  return <><output data-testid="path">{location.pathname}</output><output data-testid="search">{location.search}</output></>;
}

function Leave() {
  const navigate = useNavigate();
  return <button type="button" onClick={() => navigate('/')}>Leave</button>;
}

function setup(platform = 'first') {
  HTMLElement.prototype.scrollIntoView = vi.fn();
  const ref = createRef<ComposerHandle>();
  const callbacks = { adoptPlatform: vi.fn(), pick: vi.fn(), agent: vi.fn(), reasoning: vi.fn(), onSend: vi.fn(async () => {}) };
  render(<ConfirmProvider><MemoryRouter initialEntries={[`/session/ocm_example?platform=${platform}`]}>
    <Routes>
      <Route path="/" element={<p>Session list</p>} />
      <Route path="/session/:id" element={<SessionComposerSlot onAdoptPlatform={callbacks.adoptPlatform} sessionId="ocm_example" platformId={platform} directory="/repo" firstUnreadMessageId={null} onJumpToUnread={vi.fn()}
        composer={{ composerRef: ref, sessionId: 'ocm_example', models: ['p/source'], isRunning: false, onModelChange: callbacks.pick,
          onAgentChange: callbacks.agent, onReasoningChange: callbacks.reasoning, onSend: callbacks.onSend }} />} />
    </Routes>
    <Location />
    <Leave />
  </MemoryRouter></ConfirmProvider>);
  const open = (query = '') => act(() => ref.current!.openModelPicker(query));
  async function choose(tab = /second/i, model = 'Destination') {
    open();
    fireEvent.mouseDown(await screen.findByRole('tab', { name: tab }), { button: 0 });
    fireEvent.click(await screen.findByText(model));
  }
  function send(text: string) {
    const input = screen.getByRole('textbox');
    fireEvent.input(input, { target: { value: text } });
    fireEvent.keyDown(input, { key: 'Enter' });
  }
  return { ...callbacks, open, choose, send };
}

const mountOn = setup;
const noContent = () => new Response(null, { status: 204 });
const bodyOf = (call: number) => JSON.parse(String(fetchMock.mock.calls[call][1]?.body)) as Record<string, unknown>;
const messageURL = '/api/session/ocm_example/message?platform=first';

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

it('records another platform\'s model without calling the server', async () => {
  const { choose, pick } = setup();
  await choose();
  expect(await screen.findByText('Sending switches this conversation to Second.')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: /destination/i })).toBeInTheDocument();
  expect(fetchMock).not.toHaveBeenCalled();
  expect(pick).not.toHaveBeenCalled();
  expect(screen.getByTestId('search')).toHaveTextContent('platform=first');
});

it('sends with switchTo, then adopts the target platform and model', async () => {
  const { choose, send, pick, adoptPlatform, onSend: plainSend } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(noContent());
  send('carry on');
  await waitFor(() => expect(screen.getByTestId('search')).toHaveTextContent('platform=second'));
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][0]).toBe(messageURL);
  expect(bodyOf(0)).toEqual({ message: 'carry on', model: 'provider/destination', switchTo: 'second' });
  expect(adoptPlatform).toHaveBeenCalledWith('second', 'provider/destination', '');
  expect(pick).not.toHaveBeenCalled();
  expect(plainSend).not.toHaveBeenCalled();
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue(''));
  expect(screen.queryByText(/Sending switches/)).not.toBeInTheDocument();
});

it('confirms the inventory and resends with the token', async () => {
  const { choose, send } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(Response.json({ code: 'switch-confirm', token: 'tok-1', items: [
    { kind: 'turn', action: 'stop', description: 'The running turn' },
    { kind: 'queued', action: 'move', description: '2 queued messages' },
  ] }, { status: 409 })).mockResolvedValueOnce(noContent());
  send('carry on');
  const dialog = await screen.findByRole('dialog', { name: 'Switch to Second?' });
  expect(within(within(dialog).getByRole('region', { name: 'Switching will stop:' })).getByText('The running turn')).toBeInTheDocument();
  expect(within(within(dialog).getByRole('region', { name: 'Ocman will move:' })).getByText('2 queued messages')).toBeInTheDocument();
  expect(screen.getByText('Switching to Second…')).toBeInTheDocument();
  fireEvent.click(within(dialog).getByRole('button', { name: 'Switch and send' }));
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
  expect(bodyOf(1)).toEqual({ message: 'carry on', model: 'provider/destination', switchTo: 'second', confirm: 'tok-1' });
  await waitFor(() => expect(screen.getByTestId('search')).toHaveTextContent('platform=second'));
});

it('keeps the draft and the pending target when the confirmation is cancelled', async () => {
  const { choose, send } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(Response.json({ code: 'switch-confirm', token: 'tok-1', items: [{ kind: 'turn', action: 'stop', description: 'The running turn' }] }, { status: 409 }));
  send('carry on');
  const dialog = await screen.findByRole('dialog', { name: 'Switch to Second?' });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
  await waitFor(() => expect(dialog).not.toBeInTheDocument());
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('carry on'));
  expect(screen.getByText('Sending switches this conversation to Second.')).toBeInTheDocument();
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(screen.getByTestId('search')).toHaveTextContent('platform=first');
});

it('adopts the platform but keeps the draft when the switch happened and delivery failed', async () => {
  const { choose, send, adoptPlatform } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } }));
  send('carry on');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  await waitFor(() => expect(screen.getByTestId('search')).toHaveTextContent('platform=second'));
  expect(adoptPlatform).toHaveBeenCalledWith('second', 'provider/destination', '');
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('carry on'));
});

it('keeps the draft and the target when a switching send fails', async () => {
  const { choose, send } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(new Response('Queue unavailable', { status: 422 }));
  send('carry on');
  expect(await screen.findByText('Queue unavailable')).toBeInTheDocument();
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('carry on'));
  expect(screen.getByText('Sending switches this conversation to Second.')).toBeInTheDocument();
  expect(screen.getByTestId('search')).toHaveTextContent('platform=first');
});

it('clears the target when a model of the current platform is picked', async () => {
  const { choose, send, pick, onSend: plainSend } = setup();
  await choose();
  await screen.findByText('Sending switches this conversation to Second.');
  await choose(/first/i, 'source');
  await waitFor(() => expect(pick).toHaveBeenCalledWith('p/source'));
  expect(screen.queryByText(/Sending switches/)).not.toBeInTheDocument();
  send('stay here');
  await waitFor(() => expect(plainSend).toHaveBeenCalledWith('stay here', undefined, false, undefined, expect.any(String)));
  expect(fetchMock).not.toHaveBeenCalled();
});

it('queues the chosen platform without changing the route before delivery', async () => {
  const { choose, onSend: plainSend } = setup();
  await choose();
  const input = screen.getByRole('textbox');
  fireEvent.input(input, { target: { value: 'carry on' } });
  fetchMock.mockResolvedValueOnce(new Response(null, { status: 202 }));
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
  await waitFor(() => expect(input).toHaveValue(''));
  expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toMatchObject({ queue: true, switchTo: 'second', message: 'carry on' });
  expect(plainSend).not.toHaveBeenCalled();
  expect(screen.getByTestId('search')).toHaveTextContent('platform=first');
});

it('ignores a late switch receipt after leaving the conversation', async () => {
  const { choose, send, pick, adoptPlatform } = setup();
  await choose();
  let respond!: (response: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { respond = resolve; }));
  send('carry on');
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  await act(async () => { respond(noContent()); });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  expect(screen.getByTestId('path').textContent).toBe('/');
  expect(screen.getByTestId('search')).toBeEmptyDOMElement();
  expect(pick).not.toHaveBeenCalled();
  expect(adoptPlatform).not.toHaveBeenCalled();
});

it('ignores a late partial switch receipt after leaving the conversation', async () => {
  const { choose, send, pick, adoptPlatform } = setup();
  await choose();
  let respond!: (response: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { respond = resolve; }));
  send('carry on');
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  await act(async () => { respond(new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } })); });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  expect(screen.getByTestId('path').textContent).toBe('/');
  expect(screen.getByTestId('search')).toBeEmptyDOMElement();
  expect(pick).not.toHaveBeenCalled();
  expect(adoptPlatform).not.toHaveBeenCalled();
});

const confirmBody = () => Response.json({ code: 'switch-confirm', token: 'tok-1', items: [{ kind: 'turn', action: 'stop', description: 'The running turn' }] }, { status: 409 });
const pastePNG = () => fireEvent.paste(screen.getByRole('textbox'), { clipboardData: { items: [{ type: 'image/png', getAsFile: () => new File(['image'], 'pic.png', { type: 'image/png' }) }] } });

it('settles a confirmation left open by unmounting as cancelled and keeps the draft and image', async () => {
  const { choose, send } = setup();
  await choose();
  pastePNG();
  await screen.findByRole('button', { name: 'Remove image attachment 1' });
  fetchMock.mockResolvedValueOnce(confirmBody());
  send('carry on');
  await screen.findByRole('dialog', { name: 'Switch to Second?' });
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(fetchMock).toHaveBeenCalledTimes(1);
  cleanup();
  mountOn('first');
  expect(screen.getByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('carry on'));
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
});

it('keeps recovery for the original conversation when a committed switch fails after leaving', async () => {
  const { choose, send } = setup();
  await choose();
  pastePNG();
  await screen.findByRole('button', { name: 'Remove image attachment 1' });
  let respond!: (response: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { respond = resolve; }));
  send('carry on');
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  await act(async () => { respond(new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } })); });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  cleanup();
  mountOn('second');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('carry on'));
});

it('clears a committed switch error when an ordinary retry begins', async () => {
  const { choose, send } = setup();
  await choose();
  fetchMock.mockResolvedValueOnce(new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } }));
  send('carry on');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  cleanup();
  const { onSend } = mountOn('second');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  send('carry on');
  await waitFor(() => expect(onSend).toHaveBeenCalled());
  expect(screen.queryByText('Delivery failed')).not.toBeInTheDocument();
});

it('does not hand an old submission\'s image to a composer reopened before it failed', async () => {
  const { choose, send } = setup();
  await choose();
  pastePNG();
  await screen.findByRole('button', { name: 'Remove image attachment 1' });
  let respond!: (response: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { respond = resolve; }));
  send('carry on');
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  cleanup();
  mountOn('first');
  await screen.findByRole('textbox');
  await act(async () => { respond(new Response('Queue unavailable', { status: 422 })); });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  cleanup();
  mountOn('first');
  await screen.findByRole('textbox');
  expect(screen.queryByRole('button', { name: 'Remove image attachment 1' })).not.toBeInTheDocument();
  expect(screen.queryByText('Queue unavailable')).not.toBeInTheDocument();
});

async function leaveWithPendingImageSend() {
  const { choose } = setup();
  await choose();
  pastePNG();
  await screen.findByRole('button', { name: 'Remove image attachment 1' });
  let respond!: (response: Response) => void;
  fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { respond = resolve; }));
  fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Enter' });
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }));
  await screen.findByText('Session list');
  cleanup();
  return async () => {
    await act(async () => { respond(new Response('Delivery failed', { status: 502, headers: { 'X-Ocman-Switched': 'second' } })); });
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)); });
  };
}

it('recovers an image-only send after an untouched reopen once the switch commits', async () => {
  const fail = await leaveWithPendingImageSend();
  mountOn('first');
  await screen.findByRole('textbox');
  cleanup();
  await fail();
  mountOn('second');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
});

it('hands a late failure to the untouched composer that is open', async () => {
  const fail = await leaveWithPendingImageSend();
  mountOn('second');
  await screen.findByRole('textbox');
  await fail();
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(await screen.findByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
});

it('ignores stale restore approval after another failed send arrives', async () => {
  mountOn('second');
  fireEvent.input(await screen.findByRole('textbox'), { target: { value: 'current draft' } });
  const deliver = (text: string) => act(() => keepRetry('ocm_example', {
    platform: 'second', error: `Failed: ${text}`, apart: { text }, attachments: { images: [], files: [] },
  }, false));
  deliver('older');
  fireEvent.click(screen.getByRole('button', { name: 'Restore failed message' }));
  const replace = await screen.findByRole('button', { name: 'Replace draft' });
  deliver('newer');
  await act(async () => { fireEvent.click(replace); });
  expect(screen.getByRole('textbox')).toHaveValue('current draft');
  expect(screen.getByText('Failed: newer')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Restore failed message' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Replace draft' }));
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('newer'));
});

it('preserves the newer attachment when a separate retry arrives', async () => {
  const fail = await leaveWithPendingImageSend();
  mountOn('second');
  await screen.findByRole('textbox');
  pastePNG();
  const image = await screen.findByRole('button', { name: 'Remove image attachment 1' });
  await fail();
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(image).toBeInTheDocument();
});

it('keeps a late failure apart from unsaved text typed in the open composer', async () => {
  const fail = await leaveWithPendingImageSend();
  mountOn('second');
  const input = await screen.findByRole('textbox');
  fireEvent.input(input, { target: { value: 'new words' } });
  await fail();
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'Remove image attachment 1' })).not.toBeInTheDocument();
  expect(screen.getByRole('textbox')).toHaveValue('new words');
  fireEvent.click(await screen.findByRole('button', { name: 'Restore failed message' }));
  const dialog = await screen.findByRole('dialog', { name: 'Replace current draft?' });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
  expect(screen.getByRole('textbox')).toHaveValue('new words');
  fireEvent.click(screen.getByRole('button', { name: 'Restore failed message' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Replace draft' }));
  expect(await screen.findByRole('button', { name: 'Remove image attachment 1' })).toBeInTheDocument();
});

it('keeps a late failure apart from a saved draft when reopened', async () => {
  const fail = await leaveWithPendingImageSend();
  mountOn('first');
  const input = await screen.findByRole('textbox');
  fireEvent.input(input, { target: { value: 'new words' } });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 350)); });
  cleanup();
  await fail();
  mountOn('second');
  expect(await screen.findByText('Delivery failed')).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'Remove image attachment 1' })).not.toBeInTheDocument();
  await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue('new words'));
  expect(screen.getByRole('button', { name: 'Restore failed message' })).toBeInTheDocument();
});

it('switches and confirms from an open page after a rebuild removed its old chunks', async () => {
  const gone = () => { throw new TypeError('Importing a module script failed.'); };
  vi.doMock('./platformSwitchSend', gone);
  vi.doMock('./SwitchConfirmDialog', gone);
  try {
    const { choose, send } = setup();
    await choose();
    fetchMock.mockResolvedValueOnce(Response.json({ code: 'switch-confirm', token: 'tok-1', items: [
      { kind: 'turn', action: 'stop', description: 'The running turn' },
    ] }, { status: 409 })).mockResolvedValueOnce(noContent());
    send('carry on');
    fireEvent.click(await screen.findByRole('button', { name: 'Switch and send' }));
    await waitFor(() => expect(screen.getByTestId('search')).toHaveTextContent('platform=second'));
    expect(bodyOf(1)).toMatchObject({ confirm: 'tok-1' });
  } finally {
    vi.doUnmock('./platformSwitchSend');
    vi.doUnmock('./SwitchConfirmDialog');
  }
});
