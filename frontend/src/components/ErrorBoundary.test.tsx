// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { lazy, Suspense, type ErrorInfo } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { ErrorBoundary } from './ErrorBoundary';
import styles from './PageState.module.css';

// remoteLog is hit from componentDidCatch. We mock it so the test asserts
// the boundary forwards crashes to the server log without performing a real
// fetch.
vi.mock('../lib/remoteLog', () => ({
  remoteLog: {
    debug: vi.fn(),
    info: vi.fn(),
    warn: vi.fn(),
    error: vi.fn(),
  },
}));

import { remoteLog } from '../lib/remoteLog';

const mockedError = remoteLog.error as ReturnType<typeof vi.fn>;

beforeEach(() => {
  mockedError.mockClear();
});

describe('ErrorBoundary', () => {

  it('reports caught errors through remoteLog.error and invokes onError', () => {
    const onError = vi.fn();
    const boundary = new ErrorBoundary({
      children: null,
      name: 'unit-test',
      onError,
    });
    const err = new Error('kaboom');
    const info: ErrorInfo = { componentStack: '\n  at Crash' };

    boundary.componentDidCatch(err, info);

    expect(mockedError).toHaveBeenCalledTimes(1);
    expect(mockedError).toHaveBeenCalledWith(
      'ErrorBoundary[unit-test] caught error',
      expect.objectContaining({
        message: 'kaboom',
        componentStack: '\n  at Crash',
      }),
    );
    expect(onError).toHaveBeenCalledWith(err, info);
  });

  it('auto-resets when resetKey changes after an error', () => {
    const onReset = vi.fn();
    const boundary = new ErrorBoundary({
      children: null,
      resetKey: '/a',
      onReset,
    });
    boundary.state = { error: new Error('stale') };
    const setState = vi.fn();
    boundary.setState = setState as unknown as typeof boundary.setState;

    boundary.componentDidUpdate({
      children: null,
      resetKey: '/b',
    });

    expect(setState).toHaveBeenCalledWith({ error: null });
    expect(onReset).toHaveBeenCalledTimes(1);
  });

  it('renders the inline-variant fallback when inline=true and an error is captured', () => {
    // Render a boundary whose initial state already has an error so we don't
    // need a DOM environment to trigger it. React's renderToStaticMarkup
    // calls render() directly, which reads state.error.
    class PreErrored extends ErrorBoundary {
      override state = { error: new Error('display error') };
    }
    const html = renderToStaticMarkup(
      <PreErrored inline>
        <span>hidden</span>
      </PreErrored>,
    );
    expect(html).toContain(`${styles.root} ${styles.error} ${styles.compact}`);
    expect(html).toContain('display error');
    expect(html).toContain('Try again');
    expect(html).toContain('oc-button');
    expect(html).not.toContain('<span>hidden</span>');
  });

  it('honours the static fallback prop over the default UI', () => {
    class PreErrored extends ErrorBoundary {
      override state = { error: new Error('hidden') };
    }
    const html = renderToStaticMarkup(
      <PreErrored fallback={<div className="custom-fb">custom</div>}>
        <span>kids</span>
      </PreErrored>,
    );
    expect(html).toContain('custom-fb');
    expect(html).toContain('custom');
    expect(html).not.toContain('Something went wrong');
    expect(html).not.toContain('Try again');
  });

  it.each([
    'Failed to fetch dynamically imported module: http://localhost:8228/assets/page-abc.js',
    'error loading dynamically imported module: http://localhost:8228/assets/page-abc.js',
    'Importing a module script failed.',
  ])('offers a page refresh when a lazy import fails with %s', async message => {
    const MissingPage = lazy(() => Promise.reject(new TypeError(message)));
    render(
      <ErrorBoundary>
        <Suspense fallback={null}><MissingPage /></Suspense>
      </ErrorBoundary>,
      { onCaughtError: () => {} },
    );

    const refresh = await screen.findByRole('button', { name: 'Refresh page' });
    expect(refresh).toBeVisible();
    expect(screen.getByText(/the app may have been rebuilt or updated/i)).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Try again' })).not.toBeInTheDocument();

    const reload = vi.fn();
    vi.stubGlobal('window', { location: { reload } });
    try {
      fireEvent.click(refresh);
      expect(reload).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });

});
