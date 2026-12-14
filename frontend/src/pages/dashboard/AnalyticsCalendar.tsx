import { InlineAlert } from '../../components/InlineAlert';
import { useQuery } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { fetchJSON } from '../../lib/api.requests';
import { LoadingState } from '../../components/LoadingState';
import { PageState } from '../../components/PageState';
import { HubCalendar } from './analyticsView';
export function AnalyticsCalendar({ children }: { children: ReactNode }) {
  const calendar = useQuery({
    queryKey: ['analytics-calendar'],
    queryFn: ({ signal }) => fetchJSON<{ today: string }>('/api/analytics/calendar', signal),
    refetchInterval: 60000,
  });
  if (!calendar.data?.today)
    return calendar.isLoading ? (
      <LoadingState>Loading calendar…</LoadingState>
    ) : (
      <PageState
        error
        title="Calendar unavailable"
        description="Could not read the hub date."
        onRetry={() => void calendar.refetch()}
      />
    );
  return (
    <HubCalendar.Provider value={calendar.data.today}>
      {calendar.isRefetchError && (
        <InlineAlert compact tone="warning" onRetry={() => void calendar.refetch()} retrying={calendar.isFetching}>
          Hub date may be stale. Calendar refresh failed.
        </InlineAlert>
      )}
      {children}
    </HubCalendar.Provider>
  );
}
