import { useEffect, useMemo, useRef, useState } from 'react';
import { api, type NewSessionTarget, type SessionModelsResponse } from '../../lib/api';
import { availabilityUnknown } from '../../lib/modelAvailability';
import { cacheNewSessionCatalog, forgetNewSessionCatalog, getNewSessionCatalog } from '../../lib/newSessionCatalogCache';
import { loadProjectSettings } from '../../lib/projectSettingsCache';
import { prepareDraftCatalog, type DraftCatalog } from './draftCatalog';
import { basePlatform, splitModelRef } from '../../lib/modelRef';
import { onSessionModelsChanged, onSseConnect } from '../../lib/useGlobalEvents';

// Optional model discovery enriches the picker, never the submission gate.
export function useDraftCatalog(target: NewSessionTarget, key: string, request: string, pendingClone = false): {
  catalog: DraftCatalog | undefined; defaultCatalog: DraftCatalog | undefined; catalogReady: boolean; catalogError: string;
} {
  const { directory, remoteId, platform } = target;
  const cached = useMemo(() => {
    const entry = getNewSessionCatalog(key);
    return entry && entry.models.models.length > 0 ? entry : undefined;
  }, [key]);
  const [prepared, setPrepared] = useState<{ key: string; request: string; catalog: DraftCatalog }>();
  const [inventory, setInventory] = useState<{ request: string; models: SessionModelsResponse }>();
  const [preview, setPreview] = useState<{ key: string; request: string; announced: boolean; catalog: DraftCatalog }>();
  // Request whose list changed while it was being prepared.
  const changedWhilePreparing = useRef('');
  const reloadInventory = useRef<(() => void) | undefined>(undefined);
  const [failure, setFailure] = useState<{ request: string; message: string }>();
  useEffect(() => {
    const controller = new AbortController();
    const target = { directory, remoteId, platform, ...(pendingClone ? { pendingClone } : {}) };
    Promise.all([
      api.prepareSession({ ...target, selectedOnly: true }, controller.signal),
      loadProjectSettings(directory, remoteId),
    ]).then(async ([initial, settings]) => {
      const preferred = splitModelRef(settings.defaults?.model || initial.projectDefaultModel || '').platform;
      const selected = preferred && preferred.startsWith('cnx_') && !platform && basePlatform(initial.platform) !== preferred;
      const result = selected ? await api.prepareSession({ ...target, platform: !remoteId || remoteId === 'local' ? preferred : `r-${remoteId}:${preferred}`, selectedOnly: true }, controller.signal) : initial;
      if (controller.signal.aborted) return;
      const catalog = prepareDraftCatalog(result, settings);
      if (catalog.models.models.length > 0) cacheNewSessionCatalog(key, catalog);
      else forgetNewSessionCatalog(key);
      setPrepared({ key, request, catalog });
      // The picker's list comes from the backend's cache, with the machine's
      // other platforms when they are offered too. Neither it nor its failures
      // change the prepared defaults or whether the draft can be submitted.
      const alone = result.additionalModels === false;
      let latest = 0;
      const loadInventory = () => {
        latest += 1;
        const read = latest;
        api.prepareSession({
          ...target, platform: result.platform, modelsOnly: true, ...(alone ? { selectedOnly: true } : {}),
        }, controller.signal).then((inventory) => {
          if (controller.signal.aborted || read !== latest) return;
          if (inventory.platform !== result.platform) throw new Error('Model catalog returned a different connection');
          const enriched = { ...catalog, models: prepareDraftCatalog(inventory, settings).models };
          if (enriched.models.models.length > 0) cacheNewSessionCatalog(key, enriched);
          setInventory({ request, models: enriched.models });
        }).catch(() => {
          // Without an answer the prepared list stays, or replaces a preview.
          if (controller.signal.aborted || read !== latest) return;
          setInventory((shown) => shown?.request === request ? shown : { request, models: catalog.models });
        });
      };
      reloadInventory.current = loadInventory;
      // A list that changed meanwhile can be newer than the prepared one.
      if (!alone || changedWhilePreparing.current === request) loadInventory();
    }).catch((err) => {
      if (controller.signal.aborted) return;
      setFailure({ request, message: err instanceof Error ? err.message : String(err) });
    });
    return () => { controller.abort(); reloadInventory.current = undefined; };
  }, [directory, remoteId, platform, key, request, pendingClone]);
  const selected = prepared?.key === key ? prepared.catalog : cached;
  // Preparing waits for the platform. Until then the picker shows the list the
  // backend has cached, which never decides defaults or allows submission.
  const waiting = !selected;
  const savedPlatform = selected?.platform;
  useEffect(() => {
    const controller = new AbortController();
    const owner = { directory, remoteId, ...(pendingClone ? { pendingClone } : {}) };
    let latest = 0;
    // A saved setup can list the machine's other platforms, so its list is
    // read with them.
    const loadPreview = (announced: boolean) => {
      if (announced) changedWhilePreparing.current = request;
      latest += 1;
      const read = latest;
      (savedPlatform ? api.prepareSession({ ...owner, platform: savedPlatform, modelsOnly: true }, controller.signal)
        : api.cachedModels({ ...owner, platform }, controller.signal)).then((result) => {
        if (controller.signal.aborted || read !== latest || reloadInventory.current || result.models.models.length === 0) return;
        if (savedPlatform && result.platform !== savedPlatform) return;
        setPreview({ key, request, announced, catalog: { ...result, models: { ...result.models, models: result.models.hasProviders ? result.models.models : availabilityUnknown(result.models.models) } } });
      }).catch(() => { /* preparing reports the failure */ });
    };
    if (waiting) loadPreview(false);
    // The backend announces a cached list that turned out to be different.
    // Announcements missed while the stream was down are not replayed.
    const reread = () => {
      if (reloadInventory.current) reloadInventory.current();
      else loadPreview(true);
    };
    const offChanged = onSessionModelsChanged((change) => { if (change.directory === (pendingClone ? '' : directory)) reread(); });
    const offConnect = onSseConnect(reread);
    return () => { offChanged(); offConnect(); controller.abort(); };
  }, [waiting, savedPlatform, directory, remoteId, platform, key, request, pendingClone]);
  const ready = prepared?.request === request;
  // A list that changed during preparation stays on screen until the cache is
  // read again. Defaults and readiness come from the prepared setup alone.
  const followed = inventory?.request === request ? inventory.models
    : preview?.key === key && preview.request === request && preview.announced && preview.catalog.platform === savedPlatform
      ? preview.catalog.models : undefined;
  const catalog = useMemo(() => selected && followed ? { ...selected, models: followed } : selected, [selected, followed]);
  return {
    catalog: catalog ?? (preview?.key === key ? preview.catalog : undefined),
    defaultCatalog: selected,
    catalogReady: ready,
    catalogError: failure?.request === request ? failure.message : '',
  };
}
