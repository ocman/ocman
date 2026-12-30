import { useSearchParams } from 'react-router-dom';
import type { PluginRegistration } from '../lib/plugins';
import type { PluginUpdate } from '../lib/pluginInstall';
import { pluginConfigurationErrors } from '../lib/pluginConfigurationValidation';
import { useUnsavedChangesGuard } from '../lib/useUnsavedChangesGuard';
import { usePluginManagement } from '../lib/usePluginManagement';
import { useConfirm } from '../lib/useConfirm';
import { Drawer } from './Drawer';
import { Button } from './Control';
import { ToggleField } from './ToggleField';
import { PluginNavIcon } from './PluginNavIcon';
import { PluginStatus } from './PluginCatalogList';
import { PluginSettingsContent } from './PluginSettingsCard';
import { Tabs, TabsList, TabsTrigger, TabsContent } from './Tabs';
import styles from './PluginCatalog.module.css';

type PendingPlugin = NonNullable<PluginRegistration['pending']>;

function PendingReview({ plugin, pending }: { plugin: PluginRegistration; pending: PendingPlugin }) {
  const added = pending.description.requestedGrants?.filter((grant) => !plugin.description.requestedGrants?.includes(grant)) ?? [];
  const scopeChanged = pending.description.scope !== plugin.description.scope;
  const settings = Object.values(pluginConfigurationErrors({ ...plugin, description: pending.description }));
  return <>
    <p>Version {plugin.description.version} → {pending.description.version}</p>
    <p>Checksum <code className={styles.checksum}>{pending.checksum}</code></p>
    {added.length > 0 && <p>New grants requested: {added.join(', ')}</p>}
    {scopeChanged && <p>Execution scope changes from {plugin.description.scope} to {pending.description.scope}.</p>}
    {settings.length > 0 && <p>Settings to complete: {settings.join(' ')}</p>}
    {(added.length > 0 || scopeChanged || settings.length > 0) && <p><strong>The plugin will stop and stay disabled until you {settings.length > 0 ? 'complete its settings and enable it' : 'review and enable it'}.</strong></p>}
  </>;
}

export type PluginSettingsView = 'settings' | 'permissions' | 'diagnostics';
const views: PluginSettingsView[] = ['settings', 'permissions', 'diagnostics'];

export function PluginSettingsDrawer({ plugin, owner, ownerName, update, onUpdate, refresh, tab, dirty, onDirtyChange }: {
  plugin: PluginRegistration; owner: string; ownerName: string; update?: PluginUpdate; onUpdate: (source: string) => void; refresh: () => Promise<void>;
  tab: string | null; dirty: boolean; onDirtyChange: (dirty: boolean) => void;
}) {
  const [, setParams] = useSearchParams();
  const requested = tab as PluginSettingsView;
  const view = views.includes(requested) ? requested : 'settings';
  const management = usePluginManagement(plugin, owner, refresh, () => {
    if (view !== 'settings') setParams((previous) => { const next = new URLSearchParams(previous); next.set('pluginTab', 'settings'); return next; });
  });
  const { busy, pendingAction, review } = management;
  const confirm = useConfirm();
  async function installNew(pending: PendingPlugin) {
    if (await confirm({
      title: `Install the new version of ${plugin.description.name}?`,
      description: 'This approves the executable found in the plugin directory and replaces the running version. The previous version cannot be restored.',
      details: <PendingReview plugin={plugin} pending={pending} />,
      confirmLabel: 'Install new version',
    })) await management.mutate('install-new', { approval: pending.approval });
  }
  const { confirmDiscard } = useUnsavedChangesGuard(dirty);
  async function navigate(tab?: string) {
    if (busy || (dirty && !await confirmDiscard())) return false;
    onDirtyChange(false);
    setParams((previous) => {
      const next = new URLSearchParams(previous);
      if (tab) next.set('pluginTab', tab);
      else { next.delete('plugin'); next.delete('pluginTab'); }
      return next;
    });
    return true;
  }
  return <Drawer title={plugin.description.name} icon={<PluginNavIcon ownerId={owner} pluginId={plugin.description.id} icon={plugin.description.icon} />}
    description={`${plugin.description.version} · Host: ${ownerName}`} onClose={() => void navigate()} canClose={!busy && !review} closeLabel="Close plugin details">
    <div className={styles.detailSummary}>
      <PluginStatus plugin={plugin} />
      <div className={styles.quickActions}>
        <Button size="small" variant="ghost" onClick={() => void navigate('diagnostics')} disabled={busy}><i className="bi bi-terminal" aria-hidden="true" /> View logs</Button>
        <div className={styles.enableControl}><span>{pendingAction === 'disable' ? 'Disabling…' : pendingAction === 'enable' ? 'Enabling…' : 'Enabled'}</span>
          <ToggleField label={`Enable ${plugin.description.name}`} checked={plugin.enabled}
            disabled={busy || (!plugin.enabled && (plugin.removed || plugin.health.status === 'conflict'))}
            onChange={() => {
              if (plugin.enabled) void management.mutate('disable');
              else management.requestEnable();
            }} />
        </div>
      </div>
    </div>
    {plugin.pending && <div className={styles.detailSummary}>
      <span className={styles.muted}>New version {plugin.pending.description.version} found in the plugin directory. {plugin.description.version} keeps running until you install it.</span>
      <Button size="small" variant="accent" disabled={busy || dirty} onClick={() => { if (plugin.pending) void installNew(plugin.pending); }}>
        {pendingAction === 'install-new' ? 'Installing…' : 'Install new version'}</Button>
    </div>}
    {update && <div className={styles.detailSummary}>
      <span className={styles.muted}>{update.modified ? 'Executable replaced by hand. Originally installed' : 'Installed'} from {update.source} ({update.version})
        {update.available && ` · ${update.latest} is available`}</span>
      {(update.available || update.modified || update.method === 'checkout') && <Button size="small" variant={update.available ? 'accent' : undefined} disabled={busy || dirty}
        onClick={() => onUpdate(update.source)}>{update.method === 'checkout' ? 'Rebuild' : update.available ? 'Update' : 'Reinstall'}</Button>}
    </div>}
    <Tabs value={view} onValueChange={(tab) => void navigate(tab)}>
      <TabsList aria-label="Plugin details">
        {views.map((tab) => <TabsTrigger key={tab} value={tab} disabled={busy}>{tab[0].toUpperCase() + tab.slice(1)}</TabsTrigger>)}
      </TabsList>
      <TabsContent value={view}>
        <PluginSettingsContent plugin={plugin} owner={owner} management={management} view={view} onDirtyChange={onDirtyChange} onCancel={() => void navigate()} onOpenSettings={() => void navigate('settings')} />
      </TabsContent>
    </Tabs>
    <p className={styles.muted}>Actions affect {plugin.description.name} on {ownerName} only.</p>
  </Drawer>;
}
