import type { ReactNode } from 'react';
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
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => fetchJSON<{ required: boolean }>('/api/platform-connections/onboarding?remoteId=local', signal),
    retry: false,
  }, queryClient);
  if (!status.data) {
    const retry = () => void status.refetch();
    return <>
      <BackendStatusBanner onRetry={retry} />
      {status.error
        ? <PageState error title="Could not check platform setup" description={status.error.message} onRetry={retry} />
        : <LoadingState>Checking platform setup…</LoadingState>}
    </>;
  }
  if (!status.data.required) return children;
  return <ConnectionWelcome onFinish={() => queryClient.setQueryData(statusKey, { required: false })} />;
}
