import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { api } from '../../lib/api';
import type { SessionModelEntry, SessionModelsResponse } from '../../lib/api';
import { availabilityUnknown, lentEntries } from '../../lib/modelAvailability';
import { formatModelRef } from '../../lib/sessionStatus';
import { onSessionModelsChanged, onSseConnect } from '../../lib/useGlobalEvents';

// Per-platform epoch bumped whenever a favorite mutation succeeds so older
// in-flight session-model reads cannot bring back stale stars.
const platformFavoriteEpochs = new Map<string, number>();

function getPlatformFavoriteEpoch(platform: string | undefined): number {
  return platformFavoriteEpochs.get(platform ?? '') ?? 0;
}

function bumpPlatformFavoriteEpoch(platform: string | undefined): void {
  const key = platform ?? '';
  platformFavoriteEpochs.set(key, (platformFavoriteEpochs.get(key) ?? 0) + 1);
}

const refsOf = (entries: SessionModelEntry[]) => Array.from(new Set(entries.map((m) => formatModelRef(m.provider, m.model))));
const NO_ENTRIES: SessionModelEntry[] = [];

/** The session's model picker contents, with favorites toggled in place. The
 *  backend owns the cache and answers at once; nothing is kept here. */
export function useModelCatalog(
  id: string | undefined,
  platform: string | undefined,
  directory: string | undefined,
  sessionLoaded: boolean,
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
  // The list stays on screen until the next session's answer replaces it, so
  // model names do not flicker. Another platform's list is never shown, and
  // another session's only without what belongs to that session or directory.
  const [list, setList] = useState<{ id?: string; platform?: string; directory?: string; entries: SessionModelEntry[] }>({ id, platform, directory, entries: NO_ENTRIES });
  const modelEntries = useMemo(() => {
    if (list.platform !== platform) return NO_ENTRIES;
    const sameSession = list.id === id;
    // A session's directory can be unknown until it has loaded, and can change.
    const sameDirectory = list.directory === directory ? !!directory || sameSession : sameSession && (!list.directory || !directory);
    return sameSession && sameDirectory ? list.entries : lentEntries(list.entries, sameSession, sameDirectory);
  }, [list, id, platform, directory]);
  const modelOptions = useMemo(() => refsOf(modelEntries), [modelEntries]);

  // Only a response with the live provider catalog says which models are
  // available. Otherwise show them without flagging every model as
  // unavailable, which put a warning on the model of a running session.
  const receiveModels = useCallback((resp: SessionModelsResponse) => {
    const entries = resp.models || [];
    setList({ id, platform, directory, entries: resp.hasProviders ? entries : availabilityUnknown(entries) });
  }, [id, platform, directory]);

  // `reload` skips the backend's cache, for an explicit reload or restart of
  // the session's platform.
  const refreshModels = useCallback((signal?: AbortSignal, options?: { reload?: boolean }) => {
    const run = (reload: boolean) => {
      if (!id || activeScope.current !== scope) return;
      if (!reload && pendingReload.current !== 0) {
        deferredRead.current = true;
        return;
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
        if (deferred && !succeeded) run(false);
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
          run(reload);
          return;
        }
        settleReload(current);
        if (current) receiveModels(resp);
      }).catch(() => {
        settleReload(false);
        if (!isCurrent()) return;
        // Fallback: the historical-only list, and only for an empty picker, so
        // a failed refresh never wipes the list on screen.
        api.models()
          .then((models) => {
            if (!isCurrent()) return;
            const ordered = [...models].sort((a, b) => b.count - a.count);
            const entries = availabilityUnknown(ordered.map(({ provider, model }) => ({ provider, model })));
            setList((prev) => prev.platform === platform && prev.entries.length > 0 ? prev : { id, platform, directory, entries });
          })
          .catch(() => { /* keep existing data on failure */ });
      });
    };
    run(options?.reload ?? false);
  }, [id, platform, directory, receiveModels, scope]);

  // The backend answers from its cache and refreshes stale lists in the
  // background; it announces a list that changed, so read it again. Session
  // IDs are matched alone: a connection's event may name its native platform.
  // An event missed while the stream was down is not replayed, so a
  // reconnect reads the list again too.
  useEffect(() => {
    const reread = () => {
      if (!id || !sessionLoaded) return;
      refreshModels();
    };
    const offChanged = onSessionModelsChanged((change) => { if (change.sessionID === id) reread(); });
    const offConnect = onSseConnect(reread);
    return () => { offChanged(); offConnect(); };
  }, [id, sessionLoaded, refreshModels]);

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
    const flip = (favorite: boolean) => setList((prev) => ({ ...prev, entries: prev.entries.map((e) =>
      e.provider === provider && e.model === model ? { ...e, isFavorite: favorite } : e,
    ) }));
    flip(nextFavorite);
    try {
      if (nextFavorite) {
        await api.addFavorite(platform, provider, model);
      } else {
        await api.removeFavorite(platform, provider, model);
      }
      bumpPlatformFavoriteEpoch(platform);
      if (isCurrent()) refreshModels();
    } catch {
      if (isCurrent()) flip(!nextFavorite);
    } finally {
      if (isCurrent()) pendingFavorites.current.delete(key);
    }
  }, [platform, id, refreshModels, scope]);

  return { modelOptions, modelEntries, refreshModels, handleToggleFavorite };
}
