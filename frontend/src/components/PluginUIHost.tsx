import { createElement, Suspense, useEffect, useMemo, useRef, useState, type ComponentType, type ReactNode } from 'react';
import { useLocation } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import { pluginUIQueryKey, type PluginUI } from '../lib/pluginUI';
import { importPluginModule, importPluginPopover, pluginPopoverOnHover, type PluginPopoverProps, type PluginPopoverTrigger } from '../lib/pluginUIModule';
import type { PluginActionRequest } from '../lib/plugins';
import { PluginHostContext, type PluginHostValue } from '../plugin-ui/context';
// Plugins load @ocman/plugin-ui by URL, which never attaches its CSS. Import
// it here so its styles ship with the app.
import '../plugin-ui';
import { ErrorBoundary, type FallbackRender } from './ErrorBoundary';
import { ErrorState } from './ErrorState';
import { LoadingState } from './LoadingState';
import { Button } from './Control';
import { PluginActionDialog } from './PluginActionDialog';

const modules = new Map<string, Promise<ComponentType>>();
// A failed import stays failed in the browser's module map, so a retry uses
// a new URL. Remember it per bundle so a later visit keeps the working URL.
const attempts = new Map<string, number>();

function bundleURL(base: string) {
  const attempt = attempts.get(base);
  return attempt ? `${base}&attempt=${attempt}` : base;
}

function loadModule(url: string) {
  let module = modules.get(url);
  if (!module) {
    module = importPluginModule(url);
    modules.set(url, module);
  }
  return module;
}

type Loaded = { url: string; Index?: ComponentType; error?: unknown };

function PluginIndex({ url, label }: { url: string; label: string }) {
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  useEffect(() => {
    let live = true;
    loadModule(url).then((Index) => { if (live) setLoaded({ url, Index }); }, (error: unknown) => { if (live) setLoaded({ url, error }); });
    return () => { live = false; };
  }, [url]);
  if (loaded?.url !== url) return <LoadingState>Loading {label}…</LoadingState>;
  // Rethrow so the plugin's error boundary shows the failure.
  if (!loaded.Index) throw loaded.error instanceof Error ? loaded.error : new Error('The plugin UI bundle failed to load.');
  return createElement(loaded.Index);
}

/** A hub-local plugin UI the browser may mount: compatible and with a bundle. */
export type InAppUI = PluginUI & { index: NonNullable<PluginUI['index']> };

/**
 * Receives a plugin action that a surface outside the plugin's own tree should
 * run. Returns false when another action is already open.
 */
export type ActionSink = (action: { label: string; request: PluginActionRequest; done(): void; pluginId: string }) => boolean;

type PendingAction = { label: string; request: PluginActionRequest; done: () => void };

/**
 * Provides the @ocman/plugin-ui host context for one plugin and runs its
 * declared actions. Without a sink the frame owns the action dialog. With one,
 * the surface that owns the sink renders it, so unmounting this frame (for
 * example when a popover closes) never drops a running action.
 */
function PluginHostFrame({ ui, sink, children }: { ui: InAppUI; sink?: ActionSink; children: ReactNode }) {
  const client = useQueryClient();
  const [action, setAction] = useState<PendingAction | null>(null);
  const pending = useRef<PendingAction | null>(null);
  // An unmounted dialog can no longer close, so settle its caller.
  useEffect(() => () => { if (!sink) { pending.current?.done(); pending.current = null; } }, [sink]);
  const host = useMemo<PluginHostValue>(() => ({
    pluginId: ui.pluginId,
    pluginLabel: ui.pluginLabel,
    ownerId: ui.ownerId,
    basePath: `/plugins/${ui.pluginId}`,
    runAction: (actionId, context = {}) => new Promise<void>((resolve, reject) => {
      const declared = ui.actions.find((a) => a.id === actionId);
      if (!declared) { reject(new Error(`Unknown plugin action: ${actionId}`)); return; }
      const request: PluginActionRequest = { pluginId: ui.pluginId, ownerId: ui.ownerId, actionId, operationId: crypto.randomUUID(),
        placement: declared.placement, surface: 'command-palette', context: { ...context, ownerId: ui.ownerId } };
      if (sink) {
        if (!sink({ label: declared.label, request, done: resolve, pluginId: ui.pluginId })) reject(new Error('Another plugin action is already open'));
        return;
      }
      if (pending.current) { reject(new Error('Another plugin action is already open')); return; }
      pending.current = { label: declared.label, request, done: resolve };
      setAction(pending.current);
    }),
  }), [ui.pluginId, ui.pluginLabel, ui.ownerId, ui.actions, sink]);
  return <PluginHostContext.Provider value={host}>
    {children}
    {!sink && action && <PluginActionDialog label={action.label} request={action.request} onClose={() => {
      action.done();
      pending.current = null;
      setAction(null);
      void client.invalidateQueries({ queryKey: pluginUIQueryKey(ui.pluginId) });
    }} />}
  </PluginHostContext.Provider>;
}

// Loaded lazily with this module, so hovering a pill does not pull it into the startup bundle.
// eslint-disable-next-line react-refresh/only-export-components
export const popoverOpensOnHover = (ui: InAppUI) => pluginPopoverOnHover(bundleURL(ui.index.url));

/** Mounts one plugin's Index with a per-plugin Suspense and error boundary. */
export function PluginUIHost({ ui }: { ui: InAppUI }) {
  const location = useLocation();
  const [, setRetries] = useState(0);
  const url = bundleURL(ui.index.url);
  const fallback: FallbackRender = ({ reset }) => <ErrorState title="This plugin's interface failed"
    description={`${ui.pluginLabel} could not load or render. Its declarative views and settings are unaffected.`}>
    <Button onClick={() => {
      modules.delete(url);
      attempts.set(ui.index.url, (attempts.get(ui.index.url) ?? 0) + 1);
      setRetries((n) => n + 1);
      reset();
    }}>Try again</Button>
  </ErrorState>;
  return <PluginHostFrame ui={ui}>
    <ErrorBoundary name={`plugin-ui:${ui.pluginId}`} resetKey={location.pathname} fallbackRender={fallback}>
      <Suspense fallback={<LoadingState>Loading {ui.pluginLabel}…</LoadingState>}>
        <PluginIndex url={url} label={ui.pluginLabel} />
      </Suspense>
    </ErrorBoundary>
  </PluginHostFrame>;
}

/**
 * Renders a plugin's `HeaderPopover` export for one header notice. Renders
 * `fallback` when the bundle exports none or fails, so the notice still shows.
 */
export function PluginPopoverHost({ ui, noticeId, trigger, onClose, sink, fallback }: {
  ui: InAppUI;
  noticeId: string;
  trigger: PluginPopoverTrigger;
  onClose(): void;
  sink: ActionSink;
  fallback: ReactNode;
}) {
  const url = bundleURL(ui.index.url);
  const [loaded, setLoaded] = useState<{ url: string; Popover?: ComponentType<PluginPopoverProps> | null; error?: boolean } | null>(null);
  useEffect(() => {
    let live = true;
    importPluginPopover(url).then((Popover) => { if (live) setLoaded({ url, Popover }); }, () => { if (live) setLoaded({ url, error: true }); });
    return () => { live = false; };
  }, [url]);
  if (loaded?.url !== url) return <LoadingState>Loading {ui.pluginLabel}…</LoadingState>;
  if (loaded.error || !loaded.Popover) return <>{fallback}</>;
  const Popover = loaded.Popover;
  // A render error keeps the stock summary, so the notice and its actions stay available.
  const failed: FallbackRender = () => <>{fallback}</>;
  return <PluginHostFrame ui={ui} sink={sink}>
    <ErrorBoundary name={`plugin-popover:${ui.pluginId}`} fallbackRender={failed}>
      <Popover noticeId={noticeId} trigger={trigger} onClose={onClose} />
    </ErrorBoundary>
  </PluginHostFrame>;
}
