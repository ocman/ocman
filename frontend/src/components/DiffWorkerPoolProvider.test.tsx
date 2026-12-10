// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

const providerSpy = vi.fn(({ children }: { children: React.ReactNode }) => (
  <div data-testid="worker-pool-provider">{children}</div>
));

vi.mock('@pierre/diffs/react', () => ({
  WorkerPoolContextProvider: (props: { children: React.ReactNode }) => providerSpy(props),
}));

import { DiffWorkerPoolProvider } from './DiffWorkerPoolProvider';

describe('DiffWorkerPoolProvider', () => {
  const origWorker = globalThis.Worker;

  afterEach(() => {
    globalThis.Worker = origWorker;
    providerSpy.mockClear();
  });

  it('falls back to rendering children directly when Web Workers are unavailable', () => {
    // @ts-expect-error simulating jsdom without Worker
    globalThis.Worker = undefined;
    render(<DiffWorkerPoolProvider><span>diff</span></DiffWorkerPoolProvider>);
    expect(screen.getByText('diff')).toBeInTheDocument();
    expect(screen.queryByTestId('worker-pool-provider')).not.toBeInTheDocument();
  });

  it('wraps children in WorkerPoolContextProvider when Web Workers are available', () => {
    globalThis.Worker = vi.fn() as unknown as typeof Worker;
    render(<DiffWorkerPoolProvider><span>diff</span></DiffWorkerPoolProvider>);
    expect(screen.getByTestId('worker-pool-provider')).toBeInTheDocument();
    expect(providerSpy).toHaveBeenCalledOnce();
  });
});
