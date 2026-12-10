import { useEffect, useState } from 'react';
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

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const probe = async (reuseStartup: boolean) => {
      const confirmed = await bootstrap(reuseStartup ? { reuseStartup: true } : undefined);
      if (!stopped && !confirmed) timer = setTimeout(() => void probe(false), 2_000);
    };
    void probe(true);
    return () => { stopped = true; clearTimeout(timer); };
  }, [bootstrap]);

  useEffect(() => {
    if (!checking) return;
    const timer = setTimeout(() => setTimedOut(true), AUTH_BOOT_TIMEOUT_MS);
    return () => clearTimeout(timer);
  }, [checking]);

  if (checking) {
    if (timedOut) return <BackendStatusBanner force onRetry={() => void bootstrap({ force: true })} />;
    return <LoadingState className={styles.checking}>Checking authentication…</LoadingState>;
  }
  if (authRequired && !authenticated) return <Login />;
  return <>{children}</>;
}
