import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { SessionModelEntry, SessionModelsResponse } from '../../lib/api';
import { queryClient as appQueryClient } from '../../lib/queryClient';
import { formatModelRef } from '../../lib/sessionStatus';
import { onSessionModelsChanged, onSseConnect } from '../../lib/useGlobalEvents';
import {
  availabilityUnknown, mergeWithCatalog, readModelCatalog, writeModelCatalog,
} from '../../lib/modelCatalogCache';

export const SESSION_MODELS_STALE_MS = 60_000;

export function sessionModelsQueryKey(platform: string | undefined, directory: string | undefined, sessionId: string | undefined) {
  return ['session-models', platform ?? '', directory ?? '', sessionId ?? ''] as const;
}

interface CachedSessionModels {
  resp: SessionModelsResponse;
  live: boolean;
}

// Per-platform epoch bumped whenever a favorite mutation succeeds so older
// in-flight session-model reads cannot repopulate caches with stale stars.
const platformFavoriteEpochs = new Map<string, number>();

function getPlatformFavoriteEpoch(platform: string | undefined): number {
  return platformFavoriteEpochs.get(platform ?? '') ?? 0;
}

function bumpPlatformFavoriteEpoch(platform: string | undefined): void {
  const key = platform ?? '';
  platformFavoriteEpochs.set(key, (platformFavoriteEpochs.get(key) ?? 0) + 1);
}

const refsOf = (entries: SessionModelEntry[]) => Array.from(new Set(entries.map((m) => formatModelRef(m.provider, m.model))));

/** The session's model picker contents: the platform's cached catalog first,
 *  replaced by the server's list, with favorites toggled in place. */
export function useModelCatalog(
  id: string | undefined,
  platform: string | undefined,
  directory: string | undefined,
  sessionLoaded: boolean,
  liveConnection = false,
) {
  const scope = useMemo(() => ({ id, platform, directory }), [id, platform, directory]);
  const activeScope = useRef<typeof scope | null>(scope);
  const requestGeneration = useRef(0);
  const pendingFavorites = useRef(new Set<string>());
  // Generation of an explicit reload still in flight, else 0. Ordinary reads
  // meanwhile wait for it instead of superseding it: the reload's answer is
  // fresher than the backend cache. If it fails, one deferred read follows.
  const pendingReload = useRef(0);
  const deferredRead = useRef(false);
  useLayoutEffect(() => {
    activeScope.current = scope;
    pendingFavorites.current.clear();
    pendingReload.current = 0;
    deferredRead.current = false;
    return () => { activeScope.current = null; };
  }, [scope]);
  const [modelEntries, setModelEntries] = useState<SessionModelEntry[]>([]);
  const modelOptions = useMemo(() => refsOf(modelEntries), [modelEntries]);

  const applyModels = useCallback((entries: SessionModelEntry[]) => {
    setModelEntries(entries);
  }, []);
  // Seed only an empty picker so a failed refresh never wipes the list on screen.
  const seedModels = useCallback((entries: SessionModelEntry[]) => {
    setModelEntries((prev) => prev.length > 0 ? prev : entries);
  }, []);

  // Show the platform's last known catalog the moment the session loads;
  // the fetch replaces it.
  useEffect(() => {
    if (!sessionLoaded) return;
    const cached = readModelCatalog(platform, directory);
    // eslint-disable-next-line react-hooks/set-state-in-effect
    if (cached) applyModels(cached);
  }, [sessionLoaded, platform, directory, applyModels]);

  // Only a response with the live provider catalog says which models are
  // available. Without it, complete the response from the platform's last
  // live catalog, using provider details only from the same directory.
  // Failing that, show it without flagging every model as
  // unavailable, which put a warning on the model of a running session.
  const receiveModels = useCallback((resp: SessionModelsResponse) => {
    const entries = resp.models || [];
    if (resp.hasProviders) {
      writeModelCatalog(platform, entries, directory);
      applyModels(entries);
      return;
    }
    const cached = readModelCatalog(platform, directory);
    applyModels(cached ? mergeWithCatalog(entries, cached) : availabilityUnknown(entries));
  }, [platform, directory, applyModels]);

  // `force` skips the client cache; `reload` also skips the backend's cache,
  // for an explicit reload or restart of the session's platform.
  const refreshModels = useCallback((signal?: AbortSignal, options?: { force?: boolean; live?: boolean; reload?: boolean }) => {
    const run = (force: boolean, live: boolean, reload: boolean) => {
      if (!id || activeScope.current !== scope) return;
      if (!reload && pendingReload.current !== 0) {
        deferredRead.current = true;
        return;
      }
      force ||= reload;
      const queryKey = sessionModelsQueryKey(platform, directory, id);
      if (!force && directory) {
        const state = appQueryClient.getQueryState<CachedSessionModels>(queryKey);
        const hasAuthoritativeProviders = Boolean(state?.data?.resp.hasProviders);
        const fresh = state?.data !== undefined
          && !state.isInvalidated
          && (Date.now() - state.dataUpdatedAt) < SESSION_MODELS_STALE_MS
          && (hasAuthoritativeProviders || !live);
        if (fresh && state.data) {
          // Apply cached session entries to the active picker without writing
          // back to the shared directory catalog (which may hold a newer entry
          // from another session).
          const entries = state.data.resp.models || [];
          if (state.data.resp.hasProviders) {
            applyModels(entries);
          } else {
            const shared = readModelCatalog(platform, directory);
            applyModels(shared ? mergeWithCatalog(entries, shared) : availabilityUnknown(entries));
          }
          return;
        }
      }
      const generation = ++requestGeneration.current;
      if (reload) pendingReload.current = generation;
      // Only the newest reload clears it. A failed or abandoned reload lets
      // the read deferred behind it run.
      const settleReload = (succeeded: boolean) => {
        if (pendingReload.current !== generation) return;
        pendingReload.current = 0;
        const deferred = deferredRead.current;
        deferredRead.current = false;
        if (deferred && !succeeded) run(true, live, false);
      };
      const favoriteEpoch = getPlatformFavoriteEpoch(platform);
      const isCurrentRequest = () => activeScope.current === scope
        && requestGeneration.current === generation
        && !signal?.aborted;
      const isCurrent = () => isCurrentRequest() && getPlatformFavoriteEpoch(platform) === favoriteEpoch;
      (reload ? api.sessionModels(id, platform, true) : api.sessionModels(id, platform)).then((resp) => {
        const current = isCurrentRequest();
        if (current && getPlatformFavoriteEpoch(platform) !== favoriteEpoch) {
          // A favorite mutation landed on this platform while this read was in
          // flight. Reissue so the active session receives up-to-date stars
          // rather than leaving the picker empty. A reload stays a reload.
          run(true, live, reload);
          return;
        }
        settleReload(current);
        if (!current) return;
        if (directory) {
          appQueryClient.setQueryData<CachedSessionModels>(queryKey, { resp, live: live || Boolean(resp.hasProviders) });
        }
        receiveModels(resp);
      }).catch(() => {
        settleReload(false);
        if (!isCurrent()) return;
        // Fallback: the cached catalog, else the historical-only list.
        const cached = readModelCatalog(platform, directory);
        if (cached) {
          seedModels(cached);
          return;
        }
        api.models()
          .then((models) => {
            if (!isCurrent()) return;
            const ordered = [...models].sort((a, b) => b.count - a.count);
            seedModels(availabilityUnknown(ordered.map(({ provider, model }) => ({ provider, model }))));
          })
          .catch(() => { /* keep existing data on failure */ });
      });
    };
    run(options?.force ?? false, options?.live ?? liveConnection, options?.reload ?? false);
  }, [id, platform, directory, liveConnection, applyModels, receiveModels, seedModels, scope]);

  // The backend answers from its cache and refreshes stale lists in the
  // background; it announces a list that changed, so read it again. Session
  // IDs are matched alone: a connection's event may name its native platform.
  // An event missed while the stream was down is not replayed, so a
  // reconnect reads the list again too.
  useEffect(() => {
    const reread = () => {
      if (!id || !sessionLoaded) return;
      void appQueryClient.invalidateQueries({ queryKey: sessionModelsQueryKey(platform, directory, id) });
      refreshModels(undefined, { force: true });
    };
    const offChanged = onSessionModelsChanged((sessionId) => { if (sessionId === id) reread(); });
    const offConnect = onSseConnect(reread);
    return () => { offChanged(); offConnect(); };
  }, [id, platform, directory, sessionLoaded, refreshModels]);

  // Toggle a favorite model. Optimistic flip in the picker first,
  // then re-fetch for authoritative ordering. On error revert.
  const handleToggleFavorite = useCallback(async (provider: string, model: string, nextFavorite: boolean) => {
    if (!platform || !id || activeScope.current !== scope) return;
    const key = JSON.stringify([provider, model]);
    // Only one write per model until it settles; different models stay independent.
    if (pendingFavorites.current.has(key)) return;
    pendingFavorites.current.add(key);
    requestGeneration.current++;
    const isCurrent = () => activeScope.current === scope;
    const flip = (favorite: boolean) => setModelEntries((prev) => prev.map((e) =>
      e.provider === provider && e.model === model ? { ...e, isFavorite: favorite } : e,
    ));
    flip(nextFavorite);
    try {
      if (nextFavorite) {
        await api.addFavorite(platform, provider, model);
      } else {
        await api.removeFavorite(platform, provider, model);
      }
      bumpPlatformFavoriteEpoch(platform);
      void appQueryClient.invalidateQueries({ queryKey: ['session-models', platform] });
      if (isCurrent()) refreshModels(undefined, { force: true });
    } catch {
      if (isCurrent()) flip(!nextFavorite);
    } finally {
      if (isCurrent()) pendingFavorites.current.delete(key);
    }
  }, [platform, id, refreshModels, scope]);

  return { modelOptions, modelEntries, refreshModels, handleToggleFavorite };
}
