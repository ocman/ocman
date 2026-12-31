// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';

const debugLog = vi.fn();
vi.mock('./api', () => ({ api: { debugLog: (...args: unknown[]) => debugLog(...args) } }));

import { APIError } from './api.requests';
import { installRemoteLogHandlers, remoteLog } from './remoteLog';

describe('remoteLog.error', () => {
  beforeEach(() => {
    debugLog.mockClear();
    vi.spyOn(console, 'error').mockImplementation(() => {});
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    vi.spyOn(console, 'debug').mockImplementation(() => {});
  });

  it('does not report an aborted request', () => {
    remoteLog.error('Failed to refresh active session', new DOMException('Fetch is aborted', 'AbortError'));
    remoteLog.error('unhandledrejection', { reason: new DOMException('signal is aborted', 'AbortError') });
    expect(debugLog).not.toHaveBeenCalled();
    expect(console.error).not.toHaveBeenCalled();
  });

  it('reports the status and request ID of a failed API call', () => {
    remoteLog.error('Failed to rename session', new APIError('nope', 500, undefined, 'abc123def456'));
    expect(debugLog).toHaveBeenCalledWith('error', 'Failed to rename session',
      expect.objectContaining({ name: 'APIError', status: 500, requestId: 'abc123def456' }), expect.anything());
  });

  it('names the page without its identifiers', () => {
    window.history.replaceState(null, '', '/session/0123456789abcdef0123');
    remoteLog.error('boom');
    expect(debugLog.mock.calls[0][3]).toEqual({ build: expect.any(String), page: '/session/:id' });
  });

  it.each([
    ['/plugins/org.example.catalog/items/router', '/plugins/org.example.catalog/*'],
    ['/plugins/org.example.catalog', '/plugins/org.example.catalog'],
    ['/plugins/org.example.catalog/', '/plugins/org.example.catalog/'],
  ])('leaves out the part of %s that the plugin chose', (path, page) => {
    window.history.replaceState(null, '', path);
    remoteLog.error('boom');
    expect(debugLog.mock.calls[0][3]).toMatchObject({ page });
  });

  it.each([
    'ResizeObserver loop completed with undelivered notifications.',
    'ResizeObserver loop limit exceeded',
  ])('ignores benign %s window errors', (message) => {
    installRemoteLogHandlers();
    window.dispatchEvent(new ErrorEvent('error', { message, error: null }));
    expect(debugLog).not.toHaveBeenCalled();
    expect(console.error).not.toHaveBeenCalled();
  });

  it('still reports real window errors', () => {
    installRemoteLogHandlers();
    const err = new Error('boom');
    window.dispatchEvent(new ErrorEvent('error', { message: 'Uncaught Error: boom', error: err }));
    expect(debugLog).toHaveBeenCalledWith(
      'error',
      'window.onerror',
      expect.objectContaining({ message: 'Uncaught Error: boom', error: expect.objectContaining({ message: 'boom' }) }),
      expect.anything(),
    );
  });

  it('still reports ResizeObserver loop messages when an Error object is attached', () => {
    installRemoteLogHandlers();
    const message = 'ResizeObserver loop completed with undelivered notifications.';
    window.dispatchEvent(new ErrorEvent('error', { message, error: new Error(message) }));
    expect(debugLog).toHaveBeenCalledWith(
      'error',
      'window.onerror',
      expect.objectContaining({ message, error: expect.objectContaining({ message }) }),
      expect.anything(),
    );
  });
});
