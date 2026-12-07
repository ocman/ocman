import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest';
import {
  buildDirsQueryParam,
  fetchGitInfoOnce,
} from './useGitInfo';

// We cover the React hook lifecycle in component-level tests; here we
// exercise the pure helpers it composes. They're exported so the
// branching (fetch vs skip vs error handling) is testable without
// React state/effect timing.

describe('buildDirsQueryParam', () => {

  it('returns null when all entries are empty (matches "" same as no input)', () => {
    expect(buildDirsQueryParam(['', '   ', ''])).toBeNull();
  });

});

describe('fetchGitInfoOnce', () => {
  let fetchSpy: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetchSpy = vi.fn();
    globalThis.fetch = fetchSpy as unknown as typeof fetch;
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('returns an empty map without fetching when no dirs provided', async () => {
    const got = await fetchGitInfoOnce([]);
    expect(got).toEqual({});
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('fetches the canonical query and parses the response', async () => {
    fetchSpy.mockResolvedValue(
      new Response(JSON.stringify({
        '/a': { branch: 'main', ahead: 0, behind: 0, dirty: false },
        '/b': { branch: 'feat', ahead: 1, behind: 0, dirty: true },
      }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
    );

    const got = await fetchGitInfoOnce(['/a', '/b'], 'box');

    expect(got['/a'].branch).toBe('main');
    expect(got['/b'].dirty).toBe(true);
    expect(fetchSpy).toHaveBeenCalledOnce();
    const url = (fetchSpy.mock.calls[0][0] as Request).url ?? fetchSpy.mock.calls[0][0];
    expect(String(url)).toContain('/api/git/info?dirs=');
    expect(String(url)).toContain('remoteId=box');
  });

  it('returns an empty map when fetch is aborted (the caller has unmounted)', async () => {
    const ac = new AbortController();
    ac.abort();
    fetchSpy.mockImplementation((_url, init) => {
      const reason = (init as { signal?: AbortSignal })?.signal?.reason;
      return Promise.reject(reason ?? new DOMException('aborted', 'AbortError'));
    });

    const got = await fetchGitInfoOnce(['/a'], 'local', ac.signal);
    expect(got).toEqual({});
  });
});
