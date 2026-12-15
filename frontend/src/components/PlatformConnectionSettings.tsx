import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import { APIError, apiFetch, fetchJSON, raiseForUnauthorized, readJSON, throwForStatus } from '../lib/api.requests';
import type { ConnectionCheck, ConnectionInput, ConnectionPlatform, PlatformConnection } from '../lib/platformConnections';
import { readConnectionSetup, writeConnectionSetup } from '../lib/connectionSetupReceipt';
import { PlatformConnections } from './PlatformConnections';
import { PlatformSettings } from './PlatformSettings';
import { LoadingState } from './LoadingState';
import { PageState } from './PageState';
import { useUiStore } from '../lib/uiStore';
import { queryClient } from '../lib/queryClient';

export type ConnectionInventory = {
  supported: boolean;
  onboardingComplete: boolean;
  connections: PlatformConnection[];
  platforms: ConnectionPlatform[];
};

export function PlatformConnectionSettings() {
  const [params] = useSearchParams();
  const owner = params.get('remoteId') ?? 'local';
  return <OwnerConnectionSettings key={owner} owner={owner} />;
}

export function OwnerConnectionSettings({ owner, onComplete, onSaving }: {
  owner: string;
  onComplete?: (showTour: boolean) => Promise<void>;
  onSaving?: (saving: boolean) => void;
}) {
  const openProjectPalette = useUiStore(state => state.openProjectPalette);
  const endpoint = `/api/platform-connections`;
  const url = (path = '') => `${endpoint}${path}?remoteId=${encodeURIComponent(owner)}`;
  const query = useQuery({
    queryKey: ['platform-connections', owner],
    queryFn: async ({ queryKey, signal }) => {
      const previous = queryClient.getQueryData<ConnectionInventory>(queryKey);
      const next = await fetchJSON<ConnectionInventory>(url(), signal);
      const wasReady = new Set(previous?.connections.filter(row => row.enabled && row.status === 'ready').map(row => row.id));
      if (previous && next.connections.some(row => row.enabled && row.status === 'ready' && !wasReady.has(row.id))) {
        void queryClient.invalidateQueries({ queryKey: ['capabilities'] }, { cancelRefetch: false });
      }
      return next;
    },
    retry: false,
  }, queryClient);
  const inventory = query.data;
  const [recoveringActivation, setRecoveringActivation] = useState(false);
  const starting = inventory?.connections.filter(row => row.enabled && row.status === 'starting').map(row => row.id) ?? [];
  const trackingStartup = recoveringActivation || starting.length > 0;
  const startup = useQuery({
    queryKey: ['platform-connection-startup', owner, starting, recoveringActivation],
    enabled: trackingStartup,
    queryFn: async ({ signal }) => {
      const pending = await fetchJSON<string[]>(url('/startup'), signal).catch((err: unknown): string[] => {
        // An older owner cannot report pending IDs. Recover the interrupted
        // inventory read once; older owners never return Starting rows.
        if (recoveringActivation && starting.length === 0 && err instanceof APIError && [400, 404, 501].includes(err.status)) return [];
        throw err;
      });
      if (recoveringActivation || starting.some(id => !pending.includes(id))) {
        await query.refetch({ cancelRefetch: false, throwOnError: true });
        setRecoveringActivation(false);
      }
      return pending;
    },
    retry: 3,
    retryDelay: attempt => Math.min(1_000 * 2 ** attempt, 8_000),
    refetchInterval: ({ state }) => state.status === 'error' ? 15_000 : 2_000,
  }, queryClient);
  const [actionError, setError] = useState('');
  const refreshError = query.error ?? (trackingStartup ? startup.error : null);
  const error = actionError || (refreshError instanceof Error ? refreshError.message : '');
  const [receipt, setReceipt] = useState(() => readConnectionSetup(owner));
  async function load(activation = false) {
    setError('');
    const result = await query.refetch();
    if (result.isSuccess || activation) setRecoveringActivation(result.isError);
    await queryClient.invalidateQueries({ queryKey: ['capabilities'] });
  }

  async function request(path: string, method: string, body?: unknown) {
    const response = await apiFetch(url(path), { method, ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) });
    await raiseForUnauthorized(response);
    if (!response.ok) await throwForStatus(response);
    return response;
  }
  function remember(value?: ConnectionInput) {
    setReceipt(value);
    writeConnectionSetup(owner, value);
  }
  async function abandon() {
    if (receipt?.reservationId) await request(`/setup/${encodeURIComponent(receipt.reservationId)}`, 'DELETE');
    remember();
    await load();
  }
  async function check(input: ConnectionInput): Promise<ConnectionCheck> {
    const sameSetup = receipt && receipt.kind === input.kind && receipt.configuration === input.configuration && receipt.directory === input.directory;
    const value = sameSetup ? { ...input, reservationId: input.reservationId ?? receipt.reservationId } : input;
    const body = input.connectionId ? { id: input.connectionId } : value;
    if (receipt && !sameSetup && !input.connectionId) await abandon();
    const response = await apiFetch(url('/check'), { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    await raiseForUnauthorized(response);
    if (!response.ok) {
      if (response.status === 400 && input.configuration === 'specific') {
        throw new Error('Cannot use this configuration folder. Enter the full path to an existing folder on the selected machine, without symbolic links.');
      }
      if (response.headers.get('content-type')?.includes('application/json')) {
        const failure = await readJSON<{ reservationId?: string }>(response);
        if (value.reservationId && failure.reservationId && failure.reservationId !== value.reservationId) throw new Error('The owner returned a different setup reservation. Your original setup is kept.');
        if (failure.reservationId) remember({ ...input, reservationId: failure.reservationId });
        throw new Error('Could not check setup. Your reservation is kept; retry when the owner is ready.');
      }
      await throwForStatus(response);
    }
    const result = await readJSON<ConnectionCheck>(response);
    if (value.reservationId && result.reservationId !== value.reservationId) throw new Error('The owner returned a different setup reservation. Your original setup is kept.');
    if (result.reservationId) remember({ ...input, reservationId: result.reservationId });
    if (result.status === 'starting') void load(true);
    return result;
  }
  async function update(id: string, body: { enabled: boolean } | { default: true }) {
    await request(`/${encodeURIComponent(id)}`, 'PATCH', body);
    await load('enabled' in body && body.enabled);
  }
  async function save(input: ConnectionInput, id?: string) {
    if (id) {
      await request(`/${encodeURIComponent(id)}`, 'PATCH', { name: input.name });
      await request(`/${encodeURIComponent(id)}`, 'PATCH', { enabled: input.enabled });
    } else {
      const reservationId = input.reservationId ?? receipt?.reservationId;
      if (!reservationId) throw new Error('Check setup before saving.');
      await request('', 'POST', { reservationId, name: input.name, enabled: input.enabled });
      remember();
    }
    await load(input.enabled);
  }
  async function finish(showTour: boolean, archiveOlder: boolean) {
    onSaving?.(true);
    try {
      await request('/onboarding', 'POST', onComplete ? { archiveBefore: archiveOlder ? new Date().setHours(0, 0, 0, 0) : 0 } : undefined);
      queryClient.setQueryData<ConnectionInventory>(['platform-connections', owner], current => current && { ...current, onboardingComplete: true });
      if (onComplete) await onComplete(showTour);
      else openProjectPalette();
    } catch (err) {
      if (err instanceof APIError && err.status === 409) await load();
      throw err;
    } finally {
      onSaving?.(false);
    }
  }
  if (!inventory) return error ? <PageState compact error title="Platform connections unavailable" description={error} onRetry={() => { void load(); }} /> : <LoadingState>Loading platform connections…</LoadingState>;
  if (!inventory.supported) return owner === 'local' ? <PlatformSettings /> : <PageState compact title="Connections unavailable" description="This owner does not support named platform connections." />;
  return <PlatformConnections connections={inventory.connections} platforms={inventory.platforms} machineName={owner === 'local' ? 'This machine' : owner}
    error={error} onboarding={!!onComplete || !inventory.onboardingComplete} recoveredInput={receipt} onAbandon={abandon}
    onRetry={() => { void load(); }} onCheck={check} onSave={save}
    onEnabledChange={(id, enabled) => update(id, { enabled })} onDefault={id => update(id, { default: true })}
    onRemove={async id => { await request(`/${encodeURIComponent(id)}`, 'DELETE'); await load(); }}
    onTour={onComplete ? archive => finish(true, archive) : undefined} onContinue={archive => finish(false, archive)} />;
}
