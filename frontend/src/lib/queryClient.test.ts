import { describe, expect, it } from 'vitest';
import { APIError } from './api.requests';
import { queryClient } from './queryClient';

const shouldRetry = (failureCount: number, error: unknown) => {
  const retry = queryClient.getDefaultOptions().queries?.retry;
  if (typeof retry !== 'function') throw new Error('expected a retry predicate');
  return retry(failureCount, error as Error);
};

describe('queryClient retry', () => {
  it.each([400, 404, 409, 422])('does not retry an API %i whose message is the response body', (status) => {
    expect(shouldRetry(0, new APIError('Could not load projects.', status))).toBe(false);
  });

  it('does not retry an abort', () => {
    expect(shouldRetry(0, new DOMException('aborted', 'AbortError'))).toBe(false);
  });

  it('does not retry a timeout', () => {
    expect(shouldRetry(0, new DOMException('timed out', 'TimeoutError'))).toBe(false);
  });

  it('retries a server error once', () => {
    expect(shouldRetry(0, new APIError('overloaded', 500))).toBe(true);
    expect(shouldRetry(1, new APIError('overloaded', 500))).toBe(false);
  });
});
