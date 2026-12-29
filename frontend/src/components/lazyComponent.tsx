import { lazy, Suspense, type ComponentType, type ReactNode } from 'react';
import { LoadingState } from './LoadingState';
import { ErrorBoundary } from './ErrorBoundary';

/**
 * A component whose module (and its heavy dependencies: charts, graph
 * layout, the terminal) loads on first render, behind a LoadingState.
 * `load` resolves the component, e.g. `() => import('./X').then((m) => m.X)`.
 * `placeholder` is the LoadingState's label, or an element to show instead,
 * e.g. one that reserves the component's size.
 */
export function lazyComponent<P extends object>(load: () => Promise<ComponentType<P>>, placeholder: ReactNode = 'Loading…', boundaryName?: string) {
  const Lazy = lazy(async () => ({ default: await load() }));
  const fallback = typeof placeholder === 'string' ? <LoadingState>{placeholder}</LoadingState> : placeholder;
  return function LazyComponent(props: P) {
    const content = <Suspense fallback={fallback}><Lazy {...props} /></Suspense>;
    return boundaryName ? <ErrorBoundary name={boundaryName} inline>{content}</ErrorBoundary> : content;
  };
}
