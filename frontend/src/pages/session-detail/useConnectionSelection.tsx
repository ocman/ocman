import { useCallback, useEffect, useState } from 'react';
import { useQueries, useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import { fetchJSON } from '../../lib/api.requests';
import { availabilityUnknown } from '../../lib/modelAvailability';
import { queryClient } from '../../lib/queryClient';
import { onSessionModelsChanged, onSseConnect } from '../../lib/useGlobalEvents';
import { useMachinePlatforms } from '../../lib/useCapabilities';
import type { ConnectionInventory } from '../../components/PlatformConnectionSettings';
import { InlineAlert } from '../../components/InlineAlert';
import { LoadingState } from '../../components/LoadingState';
import { PlatformLogo } from '../../components/PlatformBadge';
import type { ModelPickerContext } from '../../components/assistant/ModelPicker';
import { favoritesTab } from '../../components/assistant/favoritesTab';
import { connectionForModel, ownerConnectionID } from './connectionSelection';
import { connectionAvailabilityLabel, type PlatformConnection } from '../../lib/platformConnections';
import { basePlatform } from '../../lib/modelRef';

type Target = { directory: string; pendingClone?: boolean; existing?: boolean };

/** One account's own catalog, read without switching the draft to it. The
 *  backend answers from its cache and announces a list that changed. */
async function accountModels(owner: string, platform: string, target: Target, signal: AbortSignal) {
  const result = await api.cachedModels({ directory: target.directory, remoteId: owner, platform, ...(target.pendingClone ? { pendingClone: true } : {}) }, signal);
  if (result.platform !== platform) throw new Error('Model catalog returned a different connection');
  return result.models.hasProviders ? result.models.models : availabilityUnknown(result.models.models);
}

// Picker tabs only browse: the draft's account changes when a model is picked.
export function useConnectionSelection(owner: string, selected: string | undefined, frozen: boolean,
  catalog?: { ready: boolean; error: string; retry: () => void }, target?: Target) {
  const legacy = useMachinePlatforms(owner);
  const supported = legacy.some(entry => !!entry.kind);
  const inventory = useQuery({ queryKey: ['platform-connections', owner], queryFn: () => fetchJSON<ConnectionInventory>(`/api/platform-connections?remoteId=${encodeURIComponent(owner)}`), enabled: supported, retry: false }, queryClient);
  const fallback = target?.existing && !supported && legacy.length > 1 ? legacy.filter(p => p.capabilities.composer).map((p): PlatformConnection => ({
    id: basePlatform(p.id), kind: basePlatform(p.id), name: p.displayName, enabled: p.available,
    status: p.available ? 'ready' : 'error', configuration: 'existing', directory: target.directory, isDefault: false,
  })) : undefined;
  const all = inventory.data?.supported ? inventory.data.connections : fallback;
  const canSwitch = (id?: string) => legacy.some(p => p.id === id && p.available && p.capabilities.composer && p.capabilities.handoff?.supported);
  const connections = target?.existing ? all?.filter(c => {
    const id = ownerConnectionID(owner, c.id);
    return id === selected || (canSwitch(selected) && canSwitch(id));
  }) : all;
  const [favoriteScope, setFavoriteScope] = useState('');
  const [browse, setBrowse] = useState<{ scope: string; id: string }>();
  const scope = JSON.stringify([owner, selected, target?.directory]);
  const viewingFavorites = !!connections && !!target && favoriteScope === scope;
  const ready = (id: string) => connections?.find(c => ownerConnectionID(owner, c.id) === id && c.enabled && c.status === 'ready');
  const browsed = !viewingFavorites && !frozen && target && browse?.scope === scope ? ready(browse.id) : undefined;
  const browsedID = browsed ? ownerConnectionID(owner, browsed.id) : '';
  const other = useQuery({
    queryKey: ['picker-catalog', owner, browsedID, target?.directory, target?.pendingClone],
    queryFn: ({ signal }) => accountModels(owner, browsedID, target!, signal)
      .then(models => models.map(m => ({ ...m, platform: browsed!.id, platformName: browsed!.name }))),
    // Changes are only followed while a tab is open, so opening one reads again.
    enabled: !!browsed, retry: false, staleTime: 0,
  }, queryClient);
  // Reading favorites never switches the draft account. Each candidate is
  // checked against its own catalog so picks keep their exact account and effort.
  const sources = viewingFavorites && target ? connections.filter(c => c.enabled && c.status === 'ready' && (!frozen || ownerConnectionID(owner, c.id) === selected)).map(c => ({ c, target })) : [];
  const results = useQueries({ queries: sources.map(({ c, target }) => {
    const platform = ownerConnectionID(owner, c.id);
    return {
      queryKey: ['picker-favorites', owner, platform, target.directory, target.pendingClone],
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        const [favorites, models] = await Promise.all([api.listFavorites(platform), accountModels(owner, platform, target, signal)]);
        const starred = new Set(favorites.map(f => JSON.stringify([f.provider, f.model])));
        return models.filter(m => !m.hidden && (m.isFavorite || starred.has(JSON.stringify([m.provider, m.model]))))
          .map(m => ({ ...m, isFavorite: true, platform: c.id, platformName: c.name }));
      },
      retry: false, staleTime: 0,
    };
  }) }, queryClient);
  const browsing = !!browsed || viewingFavorites;
  useEffect(() => {
    if (!browsing) return;
    // queryKey[2] is the account. Events missed while the stream was down are
    // not replayed, so a reconnect reads every open list again.
    const reread = (platform?: string) => {
      for (const list of ['picker-catalog', 'picker-favorites']) {
        void queryClient.invalidateQueries({ queryKey: platform ? [list, owner, platform] : [list, owner] });
      }
    };
    const offChanged = onSessionModelsChanged(({ platform, directory }) => { if (directory !== undefined) reread(platform); });
    const offConnect = onSseConnect(() => reread());
    return () => { offChanged(); offConnect(); };
  }, [browsing, owner]);
  const failed = results.filter(result => result.isError);
  const loadingFavorites = results.some(result => result.isPending);
  const view = viewingFavorites ? {
    entries: results.flatMap(result => result.data ?? []),
    status: loadingFavorites || failed.length ? <>
      {loadingFavorites && <LoadingState>Loading favorites...</LoadingState>}
      {failed.length > 0 && <InlineAlert onRetry={() => { failed.forEach(result => { void result.refetch(); }); }}>Some favorites could not be loaded.</InlineAlert>}
    </> : undefined,
  } : browsed ? {
    entries: other.data ?? [],
    status: other.isError ? <InlineAlert onRetry={() => { void other.refetch(); }}>Could not load models for {browsed.name}.</InlineAlert>
      : other.isPending ? <LoadingState>Loading models...</LoadingState> : undefined,
  } : undefined;
  const platformForModel = useCallback((model: string) => connectionForModel(model, selected, owner, connections, legacy), [selected, owner, connections, legacy]);
  const tabs = connections ? {
    label: 'Model platforms', value: viewingFavorites ? favoritesTab.value : browsedID || (selected ?? ''),
    items: [...(target ? [favoritesTab] : []), ...connections.map(c => {
      const label = `${c.name}${!c.enabled || c.status !== 'ready' ? ` (${connectionAvailabilityLabel(c)})` : ''}`;
      return { value: ownerConnectionID(owner, c.id), selectLabel: label, label: <><PlatformLogo platform={c.kind} /><span title={label}>{label}</span></>,
        disabled: (frozen && ownerConnectionID(owner, c.id) !== selected) || !c.enabled || c.status !== 'ready' };
    })],
    onChange: (id: string) => {
      setFavoriteScope(id === favoritesTab.value ? scope : '');
      setBrowse(id !== favoritesTab.value && id !== selected && !frozen && ready(id) ? { scope, id } : undefined);
    },
  } : undefined;
  const status = supported && inventory.error
    ? <InlineAlert onRetry={() => { void inventory.refetch(); }}>Could not load platform connections. Retry before selecting an account.</InlineAlert>
    : catalog?.error ? <InlineAlert onRetry={catalog.retry}>{catalog.error}</InlineAlert>
    : (supported && inventory.isPending) || (catalog && !catalog.ready) ? <LoadingState>Loading models...</LoadingState> : undefined;
  const modelPicker: ModelPickerContext | undefined = tabs || status ? { tabs, status, view, onDismiss: () => setBrowse(undefined) } : undefined;
  const account = connections?.find(c => ownerConnectionID(owner, c.id) === selected);
  return { platformForModel, modelPicker, named: !!connections, account };
}
