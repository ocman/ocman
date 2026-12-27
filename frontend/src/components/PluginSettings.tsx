import { useEffect, useState, type ReactNode } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useHostCapabilities } from '../lib/settingsQueries';
import { usePluginSettingsLocation } from '../lib/usePluginSettingsLocation';
import { APIError } from '../lib/api.requests';
import { usePluginInstall } from '../lib/usePluginInstall';
import { plugins, type PluginRegistration } from '../lib/plugins';
import { pluginInstall, pluginUpdatesKey } from '../lib/pluginInstall';
import { SettingsSection } from './SettingsSection';
import { SettingRow } from './SettingRow';
import { PluginCatalogList } from './PluginCatalogList';
import { InlineAlert } from './InlineAlert';
import { PluginInstallDialog, PluginInstallNotice } from './PluginInstallDialog';
import { PluginSettingsDrawer } from './PluginSettingsDrawer';
import { PageState } from './PageState';
import { Button, ButtonGroup, SelectField } from './Control';
import styles from './PluginCatalog.module.css';

export function PluginSettings() {
  const hostsQ = useHostCapabilities();
  const hosts = hostsQ.data ?? null;
  const error = hostsQ.isError;
  const [, setParams] = useSearchParams();
  const { params, dirty, setDirty } = usePluginSettingsLocation();
  const owner = params.get('ownerId') || '';
  const selected = owner || hosts?.[0]?.remoteId || '';
  const host = hosts?.find((entry) => entry.remoteId === selected);
  const ownerControls = <SettingRow setting="plugin-owner" label="Host" compact>
    <ButtonGroup label="Plugin owner controls">
      <SelectField aria-label="Plugin owner" value={selected} onChange={(event) => setParams((previous) => {
        const next = new URLSearchParams(previous);
        next.set('ownerId', event.target.value);
        next.delete('plugin'); next.delete('pluginTab');
        return next;
      })}>
        {hosts?.map((entry) => <option key={entry.remoteId} value={entry.remoteId}>{entry.remoteName}</option>)}
        {owner && !host && <option value={owner}>{owner} (unavailable)</option>}
      </SelectField>
      <Button type="button" onClick={() => { void hostsQ.refetch(); }}>Refresh owners</Button>
    </ButtonGroup>
  </SettingRow>;
  if (!error && host?.pluginManagement) {
    return <PluginCatalog key={selected} owner={selected} ownerName={host.remoteName} ownerControls={ownerControls} params={params} dirty={dirty} onDirtyChange={setDirty} />;
  }
  return <SettingsSection title="Discovery">
    {ownerControls}
    {error ? <p role="alert">Could not load plugin owners. Refresh owners to retry.</p>
      : !hosts ? <p role="status">Loading plugin owners…</p>
        : <p role="status">Plugin management is unavailable on this owner.</p>}
  </SettingsSection>;
}

function PluginCatalog({ owner, ownerName, ownerControls, params, dirty, onDirtyChange }: {
  owner: string; ownerName: string; ownerControls: ReactNode; params: URLSearchParams; dirty: boolean; onDirtyChange: (dirty: boolean) => void;
}) {
  const [, setParams] = useSearchParams();
  const [catalog, setCatalog] = useState<PluginRegistration[] | null>(null);
  const [discovery, setDiscovery] = useState<{ filename: string; error: string }[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  const client = useQueryClient();
  // The repository an open install dialog starts from; '' asks for one.
  const [installing, setInstalling] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);
  const [checkFailed, setCheckFailed] = useState(false);
  const install = usePluginInstall(owner);
  // Keeps the last finished attempt, so dismissing its result does not cancel the refresh below.
  const [finished, setFinished] = useState('');
  if (install.finished && install.attempt !== finished) setFinished(install.attempt);
  const updates = useQuery({
    queryKey: pluginUpdatesKey(owner),
    queryFn: ({ signal }) => pluginInstall.updates(owner, signal),
    retry: false,
  });
  useEffect(() => {
    const controller = new AbortController();
    Promise.all([plugins.list(owner, controller.signal), plugins.discovery(owner, controller.signal)]).then(([result, failures]) => {
      if (!controller.signal.aborted) { setCatalog(result ?? []); setDiscovery(failures); }
    }).catch(() => { if (!controller.signal.aborted) setError(true); });
    return () => controller.abort();
  }, [owner]);

  // The dialog may be closed by the time an installation finishes.
  useEffect(() => {
    if (!finished) return;
    void client.invalidateQueries({ queryKey: pluginUpdatesKey(owner) });
    const controller = new AbortController();
    Promise.all([plugins.list(owner, controller.signal), plugins.discovery(owner, controller.signal)]).then(([result, failures]) => {
      if (!controller.signal.aborted) { setCatalog(result ?? []); setDiscovery(failures); setError(false); }
    }).catch(() => { if (!controller.signal.aborted) setError(true); });
    return () => controller.abort();
  }, [client, finished, owner]);

  async function refresh(rescan = false) {
    setBusy(true);
    try {
      setCatalog((await (rescan ? plugins.rescan(owner) : plugins.list(owner))) ?? []);
      setDiscovery(await plugins.discovery(owner));
      setError(false);
    } catch {
      setError(true);
    } finally { setBusy(false); }
  }

  async function checkUpdates() {
    setChecking(true);
    try {
      client.setQueryData(pluginUpdatesKey(owner), await pluginInstall.checkUpdates(owner));
      setCheckFailed(false);
    } catch {
      setCheckFailed(true);
    } finally { setChecking(false); }
  }

  function openInstall(source: string) {
    if (install.finished) install.acknowledge();
    if (!install.attempt) void install.rejoin();
    setInstalling(source);
  }

  /** Closes the dialog. A running installation stays followed; a result has now been seen. */
  async function closeInstall() {
    setInstalling(null);
    if (!install.finished) return;
    const { pluginId, needsReview } = install.status ?? {};
    install.acknowledge();
    if (!pluginId || !needsReview) return;
    await refresh();
    setParams((previous) => {
      const next = new URLSearchParams(previous);
      next.set('plugin', pluginId); next.set('pluginTab', 'permissions');
      return next;
    });
  }

  // An owner without this operation rejects it, which retrying cannot fix.
  const updatesUnsupported = updates.error instanceof APIError && updates.error.status === 400;

  const checkErrors = updates.data?.filter((update) => update.error) ?? [];
  const selected = catalog?.find((plugin) => plugin.description.id === params.get('plugin'));
  return <div className={styles.catalog}>
    <div className={styles.toolbar} aria-label="Plugin management">
      {ownerControls}
      <SettingRow setting="plugin-discovery" label="Discovery" compact>
        <ButtonGroup label="Plugin discovery actions">
          <Button type="button" variant="accent" disabled={catalog === null} onClick={() => openInstall('')}>Install plugin</Button>
          <Button type="button" disabled={checking || !updates.data?.length} onClick={() => { void checkUpdates(); }}>{checking ? 'Checking…' : 'Check for updates'}</Button>
          <Button type="button" disabled={busy || (catalog === null && !error)} onClick={() => { void refresh(true); }}>Rescan plugins</Button>
          <Button type="button" disabled={busy || (catalog === null && !error)} onClick={() => { void refresh(); }}>Refresh health</Button>
        </ButtonGroup>
      </SettingRow>
    </div>
    {installing === null && <PluginInstallNotice install={install} onOpen={() => setInstalling('')} onAcknowledge={() => void closeInstall()} />}
    {catalog !== null && (updatesUnsupported ? <InlineAlert tone="warning">Update checks need a newer ocman version on {ownerName}.</InlineAlert>
      : updates.isError && <InlineAlert onRetry={() => void updates.refetch()} retrying={updates.isFetching}>Could not load plugin update information.</InlineAlert>)}
    {checkFailed && <p role="alert">Could not check for plugin updates. Retry later.</p>}
    {checkErrors.length > 0 && <details className={styles.warning}>
      <summary>Could not check {checkErrors.length} {checkErrors.length === 1 ? 'plugin' : 'plugins'} for updates</summary>
      {checkErrors.map((update) => <p key={update.pluginId}>{update.pluginId}: {update.error}</p>)}
    </details>}
    {discovery.length > 0 && <details className={styles.warning}>
      <summary>{discovery.length} plugin discovery {discovery.length === 1 ? 'issue' : 'issues'}</summary>
      {discovery.map((failure) => <p role="alert" key={failure.filename}>{failure.filename}: {failure.error}</p>)}
    </details>}
    {error && catalog === null ? <PageState error title="Plugins are unavailable" description="Could not load plugins for this owner. Refresh health to retry." onRetry={() => void refresh()} retrying={busy} />
      : <>
        {error && <p role="alert">Could not load plugins for this owner. Refresh health to retry.</p>}
        {catalog === null ? <div role="status" aria-label="Loading plugins" className={styles.skeleton}>Loading plugins…
          {[0, 1, 2, 3, 4].map((row) => <div key={row} className={styles.skeletonRow} aria-hidden="true" />)}
        </div>
          : <PluginCatalogList catalog={catalog} owner={owner} updates={updates.data} />}
      </>}
    {selected && <PluginSettingsDrawer key={selected.description.id} plugin={selected} owner={owner} ownerName={ownerName} update={updates.data?.find((update) => update.pluginId === selected.description.id)} onUpdate={openInstall} refresh={() => refresh()} tab={params.get('pluginTab')} dirty={dirty} onDirtyChange={onDirtyChange} />}
    {installing !== null && <PluginInstallDialog owner={owner} ownerName={ownerName} initialSource={installing}
      installedIds={(catalog ?? []).filter((plugin) => !plugin.removed).map((plugin) => plugin.description.id)}
      install={install} onClose={() => void closeInstall()} />}
    {catalog && params.get('plugin') && !selected && <PageState compact title="Plugin is no longer available" description="It may have been removed from this host.">
      <Button onClick={() => setParams((previous) => { const next = new URLSearchParams(previous); next.delete('plugin'); next.delete('pluginTab'); return next; })}>Dismiss</Button>
    </PageState>}
  </div>;
}
