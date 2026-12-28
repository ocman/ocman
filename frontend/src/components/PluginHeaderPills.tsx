import { lazy, Suspense, useCallback, useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { noticeActionRequest, usePluginNotices, type ListedPluginNotice, type PluginNoticeAction } from '../lib/pluginNotices';
import { pluginUIQueryKey, usePluginUIs, type PluginUI } from '../lib/pluginUI';
import type { PluginActionRequest } from '../lib/plugins';
import { bindingKeys, parseBinding, useShortcutRegistry } from '../lib/shortcutRegistry';
import { Button } from './Control';
import { ErrorBoundary, type FallbackRender } from './ErrorBoundary';
import { PluginActionDialog } from './PluginActionDialog';
import { Elapsed } from './PluginNoticeToasts';
import { LoadingState } from './LoadingState';
import { Popover } from './Popover';
import type { ActionSink, InAppUI } from './PluginUIHost';
import styles from './PluginHeaderPills.module.css';

// The plugin UI host and @ocman/plugin-ui stay out of the startup bundle: they load only when a plugin popover opens.
const PluginPopoverHost = lazy(() => import('./PluginUIHost').then((module) => ({ default: module.PluginPopoverHost })));

// Below every ocman scope, so a plugin never takes over one of ocman's own shortcuts.
const PLUGIN_SHORTCUT_PRIORITY = 0;

/** A plugin action started from a pill. The container owns its dialog, so closing a popover never drops it. */
type HeaderAction = { label: string; request: PluginActionRequest; done(): void; pluginId: string };

function inApp(ui: PluginUI | undefined): InAppUI | undefined {
  return ui?.index ? { ...ui, index: ui.index } : undefined;
}

/**
 * Persistent header pills for plugin notices with `placement: "header"`. Unlike
 * toasts they cannot be dismissed: the pill stays until the plugin clears the
 * notice. A click opens the plugin's `HeaderPopover` when its in-app UI is
 * available on this hub, and otherwise a summary of the notice and its actions.
 */
export function PluginHeaderPills() {
  const { notices } = usePluginNotices();
  const { uis, error: uiError } = usePluginUIs();
  const [openKey, setOpenKey] = useState<string | null>(null);
  const [action, setAction] = useState<HeaderAction | null>(null);
  const actionRef = useRef<HeaderAction | null>(null);
  // Starts one action at a time; the dialog below outlives the popover and the pill.
  const sink = useCallback<ActionSink>((next) => {
    if (actionRef.current) return false;
    actionRef.current = next;
    setAction(next);
    // The dialog takes focus and Escape, so close the popover to let them reach it.
    setOpenKey(null);
    return true;
  }, []);
  // Settle a running action if the header unmounts before its dialog closes.
  useEffect(() => () => { actionRef.current?.done(); actionRef.current = null; }, []);
  const headers = notices.filter((item) => item.notice.placement === 'header');
  return <>
    {headers.length > 0 && <div className={`${styles.pills} header-plugin-pills`}>
      {headers.map((item) => {
        // In-app plugin UIs are hub-local. Never open a remote notice with a local plugin that shares its ID.
        const ui = uiError || item.ownerId !== 'local' ? undefined : uis.find((candidate) =>
          candidate.ownerId === item.ownerId && candidate.pluginId === item.pluginId && candidate.compatible && candidate.index);
        return <HeaderPill key={item.key} item={item} ui={inApp(ui)} open={openKey === item.key}
          onToggle={() => setOpenKey((current) => current === item.key ? null : item.key)}
          onClose={() => setOpenKey(null)}
          sink={sink} />;
      })}
    </div>}
    {action && <NoticeActionDialog key={action.request.operationId} action={action} onClose={() => {
      actionRef.current = null;
      setAction(null);
    }} />}
  </>;
}

/** Runs one header action and refreshes its notices and plugin queries when it closes. */
function NoticeActionDialog({ action, onClose }: { action: HeaderAction; onClose(): void }) {
  const client = useQueryClient();
  return <PluginActionDialog label={action.label} request={action.request} onClose={() => {
    onClose();
    action.done();
    void client.invalidateQueries({ queryKey: ['plugin-notices'] });
    void client.invalidateQueries({ queryKey: pluginUIQueryKey(action.pluginId) });
  }} />;
}

function HeaderPill({ item, ui, open, onToggle, onClose, sink }: {
  item: ListedPluginNotice;
  ui: InAppUI | undefined;
  open: boolean;
  onToggle(): void;
  onClose(): void;
  sink: ActionSink;
}) {
  const { notice } = item;
  const trigger = useRef<HTMLButtonElement>(null);
  const id = useId();
  const [position, setPosition] = useState<CSSProperties>({});
  const { key, pluginLabel } = item;
  const { shortcut, title } = notice;
  useEffect(() => {
    if (!shortcut) return;
    const { register, unregister } = useShortcutRegistry.getState();
    const id = `plugin.${key}`;
    register({
      id, scope: 'site', keys: parseBinding(shortcut), description: `${pluginLabel}: ${title}`, priority: PLUGIN_SHORTCUT_PRIORITY,
      // A plugin's settings can record a new shortcut without triggering the current one.
      enabled: () => !document.activeElement?.closest('[data-shortcut-recorder]'),
      handler: () => trigger.current?.click(),
    });
    return () => unregister(id);
  }, [key, pluginLabel, shortcut, title]);
  const onRun = (declared: PluginNoticeAction) => {
    const { label, request } = noticeActionRequest(item, declared);
    sink({ label, request, done: () => undefined, pluginId: item.pluginId });
  };
  const summary = <NoticeSummary item={item} onRun={onRun} />;
  return <>
    <Button ref={trigger} type="button" variant="ghost" size="compact" className={styles.pill} data-tone={notice.tone} aria-haspopup="dialog"
      aria-expanded={open} aria-controls={open ? id : undefined} title={shortcut ? `${title} (${bindingKeys(parseBinding(shortcut)).join('+')})` : title}
      onClick={() => {
        const rect = trigger.current?.getBoundingClientRect();
        if (rect) setPosition({ top: rect.bottom + 6, right: Math.max(12, window.innerWidth - rect.right) });
        onToggle();
      }}>
      <span className={styles.dot} aria-hidden="true" />
      <span className={styles.pillTitle}>{notice.title}</span>
      {notice.startedAt ? <Elapsed since={notice.startedAt} /> : null}
    </Button>
    <Popover open={open} onClose={onClose} triggerRef={trigger} id={id} label={`${notice.title} details`} style={position}>
      {ui ? <HostBoundary summary={summary}>
        <Suspense fallback={<LoadingState>Loading {notice.title}…</LoadingState>}>
          <PluginPopoverHost ui={ui} noticeId={notice.id} onClose={onClose} sink={sink} fallback={summary} />
        </Suspense>
      </HostBoundary> : summary}
    </Popover>
  </>;
}

/**
 * Contains a failed load of the plugin host chunk. The header sits outside the
 * routes boundary, so an uncaught import error would take the whole app down.
 */
function HostBoundary({ summary, children }: { summary: ReactNode; children: ReactNode }) {
  const failed: FallbackRender = () => <>{summary}</>;
  return <ErrorBoundary name="plugin-popover-host" fallbackRender={failed}>{children}</ErrorBoundary>;
}

function NoticeSummary({ item, onRun }: { item: ListedPluginNotice; onRun(declared: PluginNoticeAction): void }) {
  const { notice } = item;
  return <div className={styles.summary}>
    <p className={styles.heading}>{item.pluginLabel}</p>
    <p className={styles.summaryTitle}>{notice.title}</p>
    {notice.body && <p className={styles.body}>{notice.body}</p>}
    {notice.startedAt ? <p className={styles.meta}>Elapsed <Elapsed since={notice.startedAt} /></p> : null}
    {notice.actions.length > 0 && <div className={styles.actions} role="group" aria-label={`${notice.title} actions`}>
      {notice.actions.map((declared) => <Button key={declared.actionId} type="button" size="small"
        onClick={() => onRun(declared)}>{declared.label}</Button>)}
    </div>}
  </div>;
}
