import { create } from 'zustand';
import { api, AuthError, registerAuthErrorHandler } from './api';
import { APIError } from './api.requests';

/**
 * AuthStore tracks whether the server requires a password for this
 * client, and whether the client is currently authenticated.
 *
 * State lives in memory only — the cookie itself is the source of
 * truth across tabs and reloads; a persisted mirror would just
 * invite drift. The store exposes three lifecycle entry points:
 *
 *   bootstrap()   — call once at app mount; fetches /api/auth/me.
 *   login(pw)     — POST /api/auth/login; flips `authenticated` on
 *                   success.
 *   logout()      — POST /api/auth/logout; flips `authenticated` off
 *                   regardless of HTTP outcome (best-effort clear).
 *
 * The store also registers a global AuthError handler (via
 * registerAuthErrorHandler) so a 401 from any API call — typically
 * an expired cookie — immediately flips `authenticated` to false
 * and re-routes the SPA into the lockscreen.
 *
 * PWA optimisation: we cache `authRequired` in sessionStorage so
 * that on iOS Safari PWA cold-starts (where the JS context is torn
 * down on background) we can skip the blocking "Checking…" render
 * when auth is known to be off.  We only skip blocking for the
 * authRequired=false case — when auth is required we still need the
 * server to confirm the cookie is valid before showing the app.
 * bootstrap() always runs in the background to keep the cache fresh.
 */

const AUTH_REQUIRED_KEY = 'ocman:authRequired';

/**
 * Read the last-known authRequired value from sessionStorage.
 * Returns null when the cache is absent or unreadable.
 */
function readCachedAuthRequired(): boolean | null {
  try {
    const raw = sessionStorage.getItem(AUTH_REQUIRED_KEY);
    if (raw === 'true') return true;
    if (raw === 'false') return false;
  } catch {
    // sessionStorage unavailable (private-browsing restrictions, etc.)
  }
  return null;
}

function writeCachedAuthRequired(value: boolean): void {
  try {
    sessionStorage.setItem(AUTH_REQUIRED_KEY, String(value));
  } catch {
    // ignore — cache is best-effort
  }
}

/**
 * When the cached authRequired is false we know no password is
 * configured, so we can start with checking=false and render the
 * app immediately.  bootstrap() still runs in the background to
 * refresh the cache.
 *
 * When the cache is absent or true, we default to checking=true so
 * AuthGate blocks until /api/auth/me responds.
 */
const cachedAuthRequired = readCachedAuthRequired();
const initialChecking = cachedAuthRequired !== false;

type AuthStore = {
  /** True until the first /api/auth/me response (or its failure). */
  checking: boolean;
  /** True when the server has a password configured. */
  authRequired: boolean;
  /** True when the current client has a valid cookie (or auth is off). */
  authenticated: boolean;
  /** Last login error to surface on the lockscreen, or null. */
  error: string | null;
  /** True while a /api/auth/login request is in flight. */
  submitting: boolean;

  bootstrap: (options?: { force?: boolean; reuseStartup?: boolean }) => Promise<boolean>;
  login: (password: string) => Promise<boolean>;
  logout: () => Promise<void>;
  /** Internal: flip to unauthenticated after observing a 401 mid-session. */
  handleAuthError: () => void;
};

let inFlightBootstrap: { promise: Promise<boolean>; epoch: number } | null = null;
let startupBootstrap: Promise<boolean> | null = null;
let authEpoch = 0;

/**
 * Starts the initial /api/auth/me probe before React mounts so it overlaps
 * with IndexedDB draft hydration. AuthGate consumes this one-shot promise
 * on mount instead of issuing a second probe.
 */
export function startAuthBootstrap(): Promise<boolean> {
  const promise = useAuthStore.getState().bootstrap();
  startupBootstrap = promise;
  return promise;
}

export const useAuthStore = create<AuthStore>((set, get) => ({
  checking: initialChecking,
  authRequired: cachedAuthRequired ?? false,
  authenticated: true,
  error: null,
  submitting: false,

  bootstrap: (options) => {
    if (options?.reuseStartup && startupBootstrap) {
      const pending = startupBootstrap;
      startupBootstrap = null;
      return pending;
    }
    if (!options?.force && inFlightBootstrap) {
      return inFlightBootstrap.promise;
    }
    const epoch = ++authEpoch;
    const run = Promise.resolve().then(async () => {
      try {
        const me = await api.authMe();
        if (epoch !== authEpoch) return true;
        writeCachedAuthRequired(me.authRequired);
        set({
          checking: false,
          authRequired: me.authRequired,
          authenticated: me.authenticated,
        });
        return true;
      } catch (error) {
        if (epoch !== authEpoch) return true;
        // A starting/restarting backend is not evidence that auth is disabled.
        // Keep confirmed sessions mounted and initial clients behind auth until
        // a retry succeeds. Only a missing legacy endpoint allows auth-off mode.
        if (!(error instanceof APIError && error.status === 404)) return false;
        writeCachedAuthRequired(false);
        set({ checking: false, authRequired: false, authenticated: true });
        return true;
      } finally {
        if (inFlightBootstrap?.epoch === epoch) inFlightBootstrap = null;
      }
    });
    inFlightBootstrap = { promise: run, epoch };
    return run;
  },

  login: async (password: string) => {
    authEpoch++;
    inFlightBootstrap = null;
    startupBootstrap = null;
    set({ submitting: true, error: null });
    try {
      await api.authLogin(password);
      set({ submitting: false, authenticated: true, error: null });
      return true;
    } catch (err) {
      const message = err instanceof AuthError ? 'Incorrect password.'
        : err instanceof Error ? err.message
        : 'Login failed.';
      set({ submitting: false, error: message });
      return false;
    }
  },

  logout: async () => {
    authEpoch++;
    inFlightBootstrap = null;
    startupBootstrap = null;
    try {
      await api.authLogout();
    } catch {
      // Ignore — we're clearing local state regardless.
    }
    set({ authenticated: false, error: null });
  },

  handleAuthError: () => {
    // Only react once we actually know the server requires auth.
    // Before bootstrap completes, authRequired is false and a
    // spurious 401 (e.g. during a race with a just-logged-out
    // request) wouldn't flip us into the lockscreen unexpectedly.
    if (!get().authRequired) return;
    if (!get().authenticated) return;
    authEpoch++;
    inFlightBootstrap = null;
    startupBootstrap = null;
    set({ authenticated: false });
  },
}));

/**
 * installAuthIntegration wires the store to the api layer. Idempotent;
 * called from main.tsx at boot.
 */
export function installAuthIntegration(): void {
  registerAuthErrorHandler(() => {
    useAuthStore.getState().handleAuthError();
  });
}
