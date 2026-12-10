import type { ReactNode } from 'react';
import {
  WorkerPoolContextProvider,
  type WorkerInitializationRenderOptions,
  type WorkerPoolOptions,
} from '@pierre/diffs/react';

const POOL_OPTIONS: WorkerPoolOptions = {
  workerFactory: () => new Worker(new URL('@pierre/diffs/worker/worker.js', import.meta.url), { type: 'module' }),
  poolSize: 2,
};

const HIGHLIGHTER_OPTIONS: WorkerInitializationRenderOptions = {
  theme: 'catppuccin-mocha',
};

// Provides the shared @pierre/diffs Web Worker pool so Shiki syntax
// highlighting runs off the main thread. Falls back cleanly to main-thread
// highlighting in environments without Web Workers (e.g. jsdom unit tests).
export function DiffWorkerPoolProvider({ children }: { children: ReactNode }) {
  if (typeof Worker === 'undefined' || typeof WorkerPoolContextProvider !== 'function') {
    return <>{children}</>;
  }
  return (
    <WorkerPoolContextProvider poolOptions={POOL_OPTIONS} highlighterOptions={HIGHLIGHTER_OPTIONS}>
      {children}
    </WorkerPoolContextProvider>
  );
}
