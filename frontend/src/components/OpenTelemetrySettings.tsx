import { useQuery, useQueryClient } from '@tanstack/react-query';
import { fetchJSON, postJSON } from '../lib/api.requests';
import { useSettingSave } from '../lib/useSaveStatus';
import { InlineAlert } from './InlineAlert';
import { SettingRow, SettingToggle } from './SettingRow';

interface ExportPreference {
  allowed: boolean;
  active: boolean;
}

const path = '/api/settings/otel-export';
const queryKey = ['otel-export'];

export function OpenTelemetrySettings() {
  const client = useQueryClient();
  const query = useQuery({ queryKey, queryFn: ({ signal }) => fetchJSON<ExportPreference>(path, signal) });
  const save = useSettingSave();
  const persist = async (allowed: boolean) => {
    client.setQueryData(queryKey, await postJSON<ExportPreference>(path, { allowed }));
  };

  return <>
    {query.isError && <InlineAlert onRetry={() => { void query.refetch(); }}>Could not load OpenTelemetry settings.</InlineAlert>}
    <SettingRow setting="otel-export" detail={query.data && <>
      {query.data.active ? 'This instance is exporting diagnostics.' : 'This instance is not exporting diagnostics.'}
      {' Changes take effect after restarting Ocman.'}
    </>}>
      <SettingToggle ariaLabel="Allow OpenTelemetry export" checked={query.data?.allowed ?? false}
        disabled={!query.data || query.isError || save.state === 'saving'} save={save} onSave={persist} />
    </SettingRow>
    {save.state === 'error' && query.data && !query.isError && <InlineAlert compact onRetry={() => {
      const allowed = !query.data.allowed;
      void save.track(() => persist(allowed)).catch(() => {});
    }}>Could not save the export preference.</InlineAlert>}
  </>;
}
