import { useState, type ReactNode } from 'react';
import { useBackendStatus } from '../lib/backendStatus';
import { useQuery } from '@tanstack/react-query';
import { fetchJSON } from '../lib/api.requests';
import { queryClient } from '../lib/queryClient';
import { BackendStatusBanner } from './BackendStatusBanner';
import { lazyComponent } from './lazyComponent';
import { LoadingState } from './LoadingState';
import { PageState } from './PageState';

const statusKey = ['platform-onboarding', 'local'];
const ConnectionWelcome = lazyComponent(() => import('./ConnectionWelcome').then(m => m.ConnectionWelcome), 'Loading setup…', 'onboarding');

export function ConnectionOnboarding({ children }: { children: ReactNode }) {
  const [tour, setTour] = useState(false);
  const [saving, setSaving] = useState(false);
  const unreachable = useBackendStatus(s => s.unreachable);
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => fetchJSON<{ required: boolean }>('/api/platform-connections/onboarding?remoteId=local', signal),
    retry: false,
  }, queryClient);
  if (!status.data) {
    const retry = () => void status.refetch();
    return <>
      <BackendStatusBanner onRetry={retry} />
      {!unreachable && (status.error
        ? <PageState error title="Could not check platform setup" description={status.error.message} onRetry={retry} />
        : <LoadingState>Checking platform setup…</LoadingState>)}
    </>;
  }
  // A refresh can observe the committed choice before the POST returns.
  if (!status.data.required && !saving && !tour) return children;
  return <ConnectionWelcome onSaving={setSaving} onComplete={async showTour => {
    setTour(showTour);
    await queryClient.cancelQueries({ queryKey: statusKey, exact: true });
    queryClient.setQueryData(statusKey, { required: false });
  }} onFinish={() => setTour(false)} />;
}
