import { MAX_MESSAGE_BYTES, MessageTooLargeError } from './sendRefused';
import { afterEach, beforeEach, describe, it, expect, vi } from 'vitest';
import { api, AuthError, BackendUnavailableError, fetchJSON, postJSON, registerAuthErrorHandler } from './api';
import { reportConnectionDrop } from './pageResume';

vi.mock('./pageResume', () => ({ reportConnectionDrop: vi.fn() }));

// Each test installs its own fetch stub. We restore between tests so
// state doesn't leak.
function stubFetch(responder: (url: string, init?: RequestInit) => Response | Promise<Response>) {
  vi.stubGlobal('fetch', vi.fn((input: RequestInfo, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : (input as Request).url;
    return Promise.resolve(responder(url, init));
  }));
}

beforeEach(() => {
  // Reset the handler to a no-op before every test.
  registerAuthErrorHandler(() => {});
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('fetchJSON', () => {

  it('throws AuthError on 401', async () => {
    stubFetch(() => new Response('unauthorized', { status: 401 }));
    await expect(fetchJSON('/api/thing')).rejects.toBeInstanceOf(AuthError);
  });

  it('invokes the registered handler exactly once per 401', async () => {
    stubFetch(() => new Response('nope', { status: 401 }));
    const handler = vi.fn();
    registerAuthErrorHandler(handler);
    await expect(fetchJSON('/api/a')).rejects.toBeInstanceOf(AuthError);
    await expect(fetchJSON('/api/b')).rejects.toBeInstanceOf(AuthError);
    expect(handler).toHaveBeenCalledTimes(2);
    expect(handler.mock.calls[0][0]).toBeInstanceOf(AuthError);
  });
});

describe('api.sendMessage', () => {
  it('passes platform as a query parameter to avoid remote session misrouting', async () => {
    const captured: string[] = [];
    stubFetch((url) => {
      captured.push(url);
      return new Response(null, { status: 204 });
    });

    await api.sendMessage('s1', 'hello', undefined, undefined, undefined, undefined, 'r-box:opencode');

    expect(captured).toEqual(['/api/session/s1/message?platform=r-box%3Aopencode']);
  });

  it('does not retry a refusal, whatever its status', async () => {
    stubFetch(() => new Response('btw-1 is on a machine that is not connected.\n', { status: 503, headers: { 'X-Ocman-Refused': '1' } }));

    await expect(api.sendMessage('s1', 'use @btw-1')).rejects.toMatchObject({ name: 'SendRefusedError', message: 'btw-1 is on a machine that is not connected.' });
  });

  it('explains a 413 instead of repeating a proxy page or retrying', async () => {
    stubFetch(() => new Response('<html>nginx</html>', { status: 413 }));

    await expect(api.sendMessage('s1', 'hello')).rejects.toMatchObject({ name: 'MessageTooLargeError', message: expect.stringMatching(/too large to send.*images/) });
  });

  it.each([
    ['send', (text: string) => api.sendMessage('s1', text)],
    ['start', (text: string) => api.startSession({ directory: '/r', platform: 'p', send: { message: text } } as never)],
  ])('refuses an oversized %s before uploading it', async (_name, send) => {
    const captured: string[] = [];
    stubFetch((url) => { captured.push(url); return new Response('{}', { status: 413 }); });

    await expect(send('a'.repeat(MAX_MESSAGE_BYTES))).rejects.toBeInstanceOf(MessageTooLargeError);
    expect(captured).toEqual([]);
    await expect(send('small')).rejects.toBeInstanceOf(MessageTooLargeError);
    expect(captured).toHaveLength(1);
  });

  it('repeats an unanswered send under the same ID, and only that one', async () => {
    vi.useFakeTimers();
    try {
      const ids: string[] = [];
      const answers: (() => Response)[] = [
        () => { throw new TypeError('connection lost'); },
        () => new Response('starting', { status: 503 }),
        () => new Response(null, { status: 204 }),
      ];
      vi.stubGlobal('fetch', vi.fn(async (_url: string, init: RequestInit) => {
        ids.push(new Headers(init.headers).get('Idempotency-Key') ?? '');
        return (answers.shift() ?? (() => { throw new TypeError('connection lost'); }))();
      }));
      const send = (text: string) => api.sendMessage('s-repeat', text).catch(() => {});
      for (const text of ['go', 'go', 'go', 'go', 'other']) await send(text);
      vi.advanceTimersByTime(61_000);
      await send('go');

      expect(ids[0]).toMatch(/^[0-9a-f]{32}$/);
      expect(ids[1]).toBe(ids[0]);
      expect(ids[2]).toBe(ids[0]);
      // Delivered, so the same text is a new message; so is different text,
      // and so is the same text much later.
      expect(new Set(ids.slice(2)).size).toBe(4);
    } finally {
      vi.useRealTimers();
    }
  });

  it('classifies a transient server failure as retryable', async () => {
    stubFetch(() => new Response('bad gateway', { status: 502 }));

    await expect(api.sendMessage('s1', 'hello')).rejects.toBeInstanceOf(BackendUnavailableError);
  });
});

describe('api.sessionInfo', () => {
  it('routes through the compound platform and preserves old payload capability', async () => {
    const captured: string[] = [];
    stubFetch((url) => {
      captured.push(url);
      return new Response(JSON.stringify({ sessionId: 'same', supported: false }), { status: 200 });
    });

    const info = await api.sessionInfo('same', undefined, 'r-box:opencode');

    expect(captured).toEqual(['/api/session/same/info?platform=r-box%3Aopencode']);
    expect(info).not.toHaveProperty('commitCaptureSupported');
  });
});

describe('backend-down error classification', () => {

  it('replaces live streams when a request loses its connection', async () => {
    // The dropped connection can leave EventSources half-open (abort then
    // send showed nothing until a reload).
    vi.mocked(reportConnectionDrop).mockClear();
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('Load failed'))));
    await postJSON('/api/session/s/abort', undefined).catch(() => undefined);
    expect(reportConnectionDrop).toHaveBeenCalledOnce();
  });

  it('does not remap aborts', async () => {
    const abortErr = new DOMException('aborted', 'AbortError');
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(abortErr)));
    const err = await fetchJSON('/api/thing').catch((e) => e);
    expect(err).toBe(abortErr);
  });

  it.each([
    ['createSession', () => api.createSession('/dir')],
    ['queuedMessages', () => api.queuedMessages('s1')],
    ['uploadComposerAttachment', () => api.uploadComposerAttachment('s1', new File(['x'], 'x.png'))],
    ['term.createWindow', () => api.term.createWindow('/dir')],
  ])('explains invalid responses from %s', async (_name, call) => {
    stubFetch(() => new Response('<html>Proxy page</html>', { status: 200 }));
    await expect(call()).rejects.toThrow(/invalid response from ocman/i);
  });

});

// Every endpoint that reads the raw Response instead of going through
// fetchJSON / postJSON must still route a 401 into the global auth
// fan-out, otherwise an expired cookie shows a generic error instead of
// the lockscreen (see authStore.ts).
describe('raw-response endpoints raise AuthError on 401', () => {
  const cases: Array<[string, () => Promise<unknown>]> = [
    ['createSession', () => api.createSession('/some/dir')],
    ['sendMessage', () => api.sendMessage('s1', 'hi')],
    ['queuedMessages', () => api.queuedMessages('s1')],
    ['deleteQueuedMessage', () => api.deleteQueuedMessage('s1', 'q1')],
    ['moveQueuedMessage', () => api.moveQueuedMessage('s1', 'q1', 1)],
    ['uploadComposerAttachment', () => api.uploadComposerAttachment('s1', new File(['x'], 'x.png'))],
    ['term.createWindow', () => api.term.createWindow('/dir')],
    ['term.killWindow', () => api.term.killWindow('/dir', 'w1')],
  ];

  for (const [name, call] of cases) {
    it(`${name} throws AuthError and notifies the handler`, async () => {
      stubFetch(() => new Response('unauthorized', { status: 401 }));
      const handler = vi.fn();
      registerAuthErrorHandler(handler);
      await expect(call()).rejects.toBeInstanceOf(AuthError);
      expect(handler).toHaveBeenCalledTimes(1);
    });
  }

  it('keeps createSession 503 tagged as unreachable', async () => {
    stubFetch(() => new Response('no instance', { status: 503 }));
    const err = await api.createSession('/dir').catch((e) => e);
    expect(err).not.toBeInstanceOf(AuthError);
    expect((err as Error & { code?: string }).code).toBe('unreachable');
  });

  it('keeps sendMessage 409 tagged as busy', async () => {
    stubFetch(() => new Response('busy', { status: 409 }));
    const err = await api.sendMessage('s1', 'hi').catch((e) => e);
    expect(err).not.toBeInstanceOf(AuthError);
    expect((err as Error & { code?: string }).code).toBe('busy');
  });

  // A 401 with no body used to pass '' straight through, defeating the
  // default and producing a message-less AuthError.
  it.each<[string, () => Promise<unknown>]>([
    ['a raw-response endpoint', () => api.sendMessage('s1', 'hi')],
    ['fetchJSON', () => fetchJSON('/api/thing')],
  ])('falls back to a default message on an empty 401 body from %s', async (_label, call) => {
    stubFetch(() => new Response('', { status: 401 }));
    const err = await call().catch((e) => e);
    expect(err).toBeInstanceOf(AuthError);
    expect((err as Error).message).toBe('unauthorized');
  });
});

