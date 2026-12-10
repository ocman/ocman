import { useCallback, useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { useAuthStore } from '../lib/authStore';
import { lazyComponent } from './lazyComponent';
import { BackendStatusBanner } from './BackendStatusBanner';
import { LoadingState } from './LoadingState';
import styles from './AuthGate.module.css';

const AUTH_BOOT_TIMEOUT_MS = 8_000;
const Login = lazyComponent(() => import('../pages/Login').then(m => m.Login), 'Loading sign-in…', 'sign-in');

/** Keeps the app's initial requests behind the authentication probe. */
export function AuthGate({ children }: { children: ReactNode }) {
  const checking = useAuthStore((s) => s.checking);
  const authRequired = useAuthStore((s) => s.authRequired);
  const authenticated = useAuthStore((s) => s.authenticated);
  const bootstrap = useAuthStore((s) => s.bootstrap);
  const [timedOut, setTimedOut] = useState(false);

  // Single retry owner shared by initial mount, automatic backoff, and manual
  // Retry clicks so a failed forced retry still schedules automatic recovery.
  const stoppedRef = useRef(false);
  const attemptRef = useRef(0);
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  const runProbe = useCallback(function probe(options?: { force?: boolean; reuseStartup?: boolean }) {
    clearTimeout(timerRef.current);
    timerRef.current = undefined;
    const attempt = ++attemptRef.current;
    void bootstrap(options).then((confirmed) => {
      if (stoppedRef.current || attempt !== attemptRef.current || confirmed) return;
      timerRef.current = setTimeout(() => {
        probe();
      }, 2_000);
    });
  }, [bootstrap]);

  useEffect(() => {
    stoppedRef.current = false;
    runProbe({ reuseStartup: true });
    return () => {
      stoppedRef.current = true;
      clearTimeout(timerRef.current);
      timerRef.current = undefined;
    };
  }, [runProbe]);

  useEffect(() => {
    if (!checking) return;
    const timer = setTimeout(() => setTimedOut(true), AUTH_BOOT_TIMEOUT_MS);
    return () => clearTimeout(timer);
  }, [checking]);

  if (checking) {
    if (timedOut) return <BackendStatusBanner force onRetry={() => runProbe({ force: true })} />;
    return <LoadingState className={styles.checking}>Checking authentication…</LoadingState>;
  }
  if (authRequired && !authenticated) return <Login />;
  return <>{children}</>;
}
