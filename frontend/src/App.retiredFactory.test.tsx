// @vitest-environment jsdom
import { act, cleanup, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import App from './App';
import { queryClient } from './lib/queryClient';

afterEach(() => {
  cleanup();
  queryClient.clear();
  window.history.replaceState(null, '', '/');
  vi.unstubAllGlobals();
});

it('opens an old Factory URL in the app shell and follows notification links', async () => {
  const events = new EventTarget();
  vi.stubGlobal('EventSource', class extends EventTarget { close() {} });
  Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: events });
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const path = String(input).split('?')[0];
    const responses: Record<string, unknown> = {
      '/api/auth/me': { authenticated: true, authRequired: false },
      '/api/platform-connections/onboarding': { required: false },
      '/api/inbox': { items: [], unreadTotal: 0 },
      '/api/remotes': [],
      '/api/machines': [],
      '/api/projects': [],
      '/api/sessions/notify': [],
      '/api/plugins/ui': [],
      '/api/plugins/pages': [],
    };
    return Response.json(responses[path] ?? {});
  });
  vi.stubGlobal('fetch', fetch);
  try {
    window.history.replaceState(null, '', '/factory/epics/old');
    render(<App />);
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeVisible();
    const nav = within(screen.getByRole('navigation', { name: 'Main navigation' }));
    expect(nav.queryByRole('link', { name: 'Factory' })).not.toBeInTheDocument();

    act(() => events.dispatchEvent(new MessageEvent('message', { data: { type: 'ocman:navigate', url: '/missing-session' } })));
    expect(window.location.pathname).toBe('/missing-session');
    expect(fetch.mock.calls.some(([input]) => String(input).includes('/api/factory'))).toBe(false);
  } finally {
    cleanup();
    Reflect.deleteProperty(navigator, 'serviceWorker');
  }
});
