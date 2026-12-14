import { useAnalyticsView } from './analyticsView';
import { InlineAlert } from '../../components/InlineAlert';
import { usePermissionStats } from '../../lib/queries';
import { AnalyticsFilters } from './AnalyticsFilters';
import { useDashboard } from './context';
import { PermissionStatsSection } from './PermissionStatsSection';
import { ChartSkeletons } from './shared';

export function PermissionsTab() {
  const { dirScope } = useDashboard();
  const v = useAnalyticsView();
  const days = v.days;
  const statsQ = usePermissionStats({ days, ...v.range, dir: dirScope || undefined });
  const previous = usePermissionStats({ days, ...v.previous, dir: dirScope || undefined }, { enabled: !!v.previous });
  return (
    <div>
      <AnalyticsFilters compare view={v.filters().view} days={days} onDaysChange={v.filters().onDaysChange} />
      {v.previous && previous.data && (
        <p className="analytics-scope-note">
          Previous period · {previous.data.userDecisionCount} interruptions · {previous.data.observedUserWaitMs / 1000}{' '}
          s observed wait
        </p>
      )}
      {v.previous && previous.error && <InlineAlert>Comparison unavailable</InlineAlert>}
      {statsQ.error instanceof Error && <InlineAlert>{statsQ.error.message}</InlineAlert>}
      {statsQ.isLoading && !statsQ.data && (
        <ChartSkeletons labels={['Loading permission approvals', 'Loading observed user wait']} />
      )}
      {statsQ.data && <PermissionStatsSection stats={statsQ.data} />}
    </div>
  );
}
