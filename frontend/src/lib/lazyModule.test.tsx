// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { lazyModule, useLazyModule } from './lazyModule';

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

describe('lazyModule', () => {

  it('keeps the fallback when the load fails', async () => {
    const pending = deferred<string>();
    const module = lazyModule(() => pending.promise);
    function Probe() {
      return <p>{useLazyModule(module) ?? 'fallback'}</p>;
    }
    render(<Probe />);
    pending.reject(new Error('offline'));
    await expect(module.load()).rejects.toThrow('offline');
    expect(screen.getByText('fallback')).toBeInTheDocument();
  });
});
