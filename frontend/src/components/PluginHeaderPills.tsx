import { lazy, Suspense, useId, useRef, useState, type CSSProperties } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { noticeActionRequest, usePluginNotices, type ListedPluginNotice, type PluginNoticeAction } from '../lib/pluginNotices';
import { usePluginUIs, type PluginUI } from '../lib/pluginUI';
import type { PluginActionRequest } from '../lib/plugins';
import { Button } from './Control';
import { PluginActionDialog } from './PluginActionDialog';
import { Elapsed } from './PluginNoticeToasts';
import { LoadingState } from './LoadingState';
import { Popover } from './Popover';
import styles from './PluginHeaderPills.module.css';

type InAppUI = PluginUI & { index: NonNullable<PluginUI['index']> };

// The plugin UI host and @ocman/plugin-ui stay out of the startup bundle: they load only when a plugin popover opens.
const PluginPopoverHost = lazy(() => import('./PluginUIHost').then((module) => ({ default: module.PluginPopoverHost })));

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
  const [action, setAction] = useState<{ label: string; request: PluginActionRequest } | null>(null);
  const headers = notices.filter((item) => item.notice.placement === 'header');
  return <>
    {headers.map((item) => {
      // In-app plugin UIs are hub-local. Never open a remote notice with a local plugin that shares its ID.
      const ui = uiError || item.ownerId !== 'local' ? undefined : uis.find((candidate) =>
        candidate.ownerId === item.ownerId && candidate.pluginId === item.pluginId && candidate.compatible && candidate.index);
      return <HeaderPill key={item.key} item={item} ui={inApp(ui)} open={openKey === item.key}
        onToggle={() => setOpenKey((current) => current === item.key ? null : item.key)}
        onClose={() => setOpenKey(null)}
        onRun={(declared) => setAction(noticeActionRequest(item, declared))} />;
    })}
    {action && <NoticeActionDialog key={action.request.operationId} label={action.label} request={action.request} onClose={() => setAction(null)} />}
  </>;
}

/** Runs a notice action and refreshes notices when it closes. Mounted only while open, so the pills need no query client. */
function NoticeActionDialog({ label, request, onClose }: { label: string; request: PluginActionRequest; onClose(): void }) {
  const client = useQueryClient();
  return <PluginActionDialog label={label} request={request} onClose={() => {
    onClose();
    void client.invalidateQueries({ queryKey: ['plugin-notices'] });
  }} />;
}

function HeaderPill({ item, ui, open, onToggle, onClose, onRun }: {
  item: ListedPluginNotice;
  ui: InAppUI | undefined;
  open: boolean;
  onToggle(): void;
  onClose(): void;
  onRun(declared: PluginNoticeAction): void;
}) {
  const { notice } = item;
  const trigger = useRef<HTMLButtonElement>(null);
  const id = useId();
  const [position, setPosition] = useState<CSSProperties>({});
  const summary = <NoticeSummary item={item} onRun={onRun} />;
  return <>
    <Button ref={trigger} type="button" variant="ghost" size="compact" className={styles.pill} data-tone={notice.tone} aria-haspopup="dialog"
      aria-expanded={open} aria-controls={open ? id : undefined}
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
      {ui ? <Suspense fallback={<LoadingState>Loading {notice.title}…</LoadingState>}><PluginPopoverHost ui={ui} noticeId={notice.id} onClose={onClose} fallback={summary} /></Suspense> : summary}
    </Popover>
  </>;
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
