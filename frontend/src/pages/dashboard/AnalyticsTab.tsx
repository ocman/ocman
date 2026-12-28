import { SelectField } from '../../components/Control';
import { Navigate, useLocation, useNavigate, useParams } from 'react-router-dom';
import { RouteTabs } from '../../components/RouteTabs';
import { usePageTitle } from '../../lib/headerContext';
import { SubscriptionUsageHistory } from '../SubscriptionUsageHistory';
import { ActivityTab } from './ActivityTab';
import { LogsTab } from './LogsTab';
import { ModelsTab } from './ModelsTab';
import { OverviewTab } from './OverviewTab';
import { PerformanceTab } from './PerformanceTab';
import { PermissionsTab } from './PermissionsTab';
import { PullRequestsTab } from './PullRequestsTab';
import {AnalyticsCalendar} from './AnalyticsCalendar';
import './AnalyticsTab.css';

const sections = [
  ['overview', 'Overview'],
  ['models', 'Cost & models'],
  ['subscription', 'Subscription'],
  ['performance', 'Performance'],
  ['activity', 'Session trends'],
  ['pull-requests', 'Pull requests'],
  ['permissions', 'Permissions'],
  ['logs', 'Logs'],
] as const;

export function AnalyticsTab() {
  usePageTitle('Analytics');
  const { section } = useParams();
  const { search } = useLocation();
  const navigate = useNavigate();

  if (!sections.some(([id]) => id === section)) {
    return <Navigate to={`/analytics/overview${search}`} replace />;
  }

  return (
    <div className="analytics-view oc-square-selects">
      <label className="analytics-section-select">
        <span>Section</span>
        <SelectField aria-label="Analytics section" value={section} onChange={(event) => navigate({ pathname: `/analytics/${event.target.value}`, search })}>
          {sections.map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </SelectField>
      </label>
      <RouteTabs label="Analytics sections" className="analytics-tabs" tabs={sections.map(([id, label]) => ({ to: `/analytics/${id}`, label }))} />
      {section === 'subscription' ? <SubscriptionUsageHistory /> : (
        <AnalyticsCalendar>
          <div className="an-content">
            {section === 'overview' && <OverviewTab />}
            {section === 'activity' && <ActivityTab />}
            {section === 'models' && <ModelsTab />}
            {section === 'performance' && <PerformanceTab />}
            {section === 'pull-requests' && <PullRequestsTab />}
            {section === 'permissions' && <PermissionsTab />}
            {section === 'logs' && <LogsTab />}
          </div>
        </AnalyticsCalendar>
      )}
    </div>
  );
}
