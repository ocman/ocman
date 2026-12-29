import { lazy, Suspense, useCallback, useContext, useEffect, useMemo, useRef, useState, type ComponentProps } from 'react';
import { createPortal } from 'react-dom';
import { api, type PermissionRule } from '../lib/api';
import { classifyPermissionMode, PERMISSION_MODES, type PermissionMode } from '../lib/permissionModes';
import type { UseAutoApproveResult } from '../lib/useAutoApprove';
import { ErrorBoundary, ErrorFallback } from './ErrorBoundary';
import { Button } from './Control';
import { ToggleField } from './ToggleField';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { PhoneSettingsContext } from './assistant/phoneSettingsContext';
import { PhoneSettingsRow } from './assistant/PhoneSettingsRow';
import phoneStyles from './assistant/PhoneSettings.module.css';
import { useDismissOnEscape } from '../lib/useDismissOnEscape';
import { LoadingState } from './LoadingState';
import { onSessionChanged } from '../lib/useGlobalEvents';
import { eventRefresh } from '../lib/eventRefresh';
import './PermissionModeLock.css';

const LazyPermissionModePicker = lazy(() => import('./PermissionModePicker'));

function PermissionModePickerLoading({ onClose }: { onClose: () => void }) {
  useDismissOnEscape(onClose);
  return <LoadingState>Loading permission modes…</LoadingState>;
}

/** The picker renders inside the composer toolbar, which has no room for an error. */
function PermissionModePickerFailed({ onClose, ...failure }: { error: Error; reset: () => void; onClose: () => void }) {
  useDismissOnEscape(onClose);
  return createPortal(<Modal label="Permission mode" onClose={onClose}>
    <ModalHeader title="Permission mode" closeLabel="Close permission mode" onClose={onClose} />
    <ErrorFallback {...failure} inline />
  </Modal>, document.body);
}

function PermissionModePicker(props: ComponentProps<typeof LazyPermissionModePicker>) {
  return <ErrorBoundary name="permission-mode-picker"
    fallbackRender={(failure) => <PermissionModePickerFailed {...failure} onClose={props.onClose} />}>
    <Suspense fallback={<PermissionModePickerLoading onClose={props.onClose} />}><LazyPermissionModePicker {...props} /></Suspense>
  </ErrorBoundary>;
}

/**
 * Session permission-mode lock: shows the current permission posture
 * and lets the user switch between presets or toggle Ocman's AI reviewer.
 * Renders only when the caller has gated on permissionRules or autoApprove.
 */
export function PermissionModeLock({ sessionId, permissionRules = true, autoApprove }: {
  sessionId: string;
  permissionRules?: boolean;
  autoApprove?: UseAutoApproveResult;
}) {
  const [rules, setRules] = useState<PermissionRule[] | null>(null);
  const [nativeMode, setNativeMode] = useState<string | null>(null);
  const [nativePending, setNativePending] = useState(false);
  const activeSession = useRef(sessionId);
  useEffect(() => { activeSession.current = sessionId; }, [sessionId]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [pickerOpen, setPickerOpen] = useState(false);

  const [prevSessionId, setPrevSessionId] = useState(sessionId);
  if (prevSessionId !== sessionId) {
    setPrevSessionId(sessionId);
    setRules(null);
    setNativeMode(null);
    setNativePending(false);
    setSaving(false);
    setError('');
  }

  useEffect(() => {
    if (!permissionRules) return;
    let cancelled = false;
    let revision = 0;
    const load = () => {
      const current = ++revision;
      return api.getPermissionRules(sessionId)
        .then((resp) => {
          if (!cancelled && current === revision) {
            setRules(resp.rules);
            setNativeMode(resp.nativeMode?.mode ?? null);
            setNativePending(resp.nativeMode?.pending ?? false);
          }
        })
        .catch(() => {
          // No live instance / transient error: hide the passive control.
          if (!cancelled && current === revision) setRules(null);
        });
    };
    void load();
    const events = eventRefresh(load);
    const unsubscribe = onSessionChanged((id) => { if (id === sessionId) events.schedule(); });
    window.addEventListener('focus', load);
    return () => {
      cancelled = true;
      events.dispose();
      unsubscribe();
      window.removeEventListener('focus', load);
    };
  }, [sessionId, permissionRules]);

  useEffect(() => {
    const open = () => setPickerOpen(true);
    window.addEventListener('oc-permission-mode-open', open);
    return () => window.removeEventListener('oc-permission-mode-open', open);
  }, []);

  const activeRules = permissionRules ? rules : null;
  const activeNativeMode = permissionRules ? nativeMode : null;
  const activeNativePending = permissionRules ? nativePending : false;

  const modeId = activeRules === null ? '' : classifyPermissionMode(activeRules);
  const buttonLabel = permissionButtonLabel(activeRules, modeId, activeNativeMode, activeNativePending, autoApprove);

  const runSave = useCallback(async (action: () => Promise<void>, fallbackError?: string) => {
    setSaving(true);
    setError('');
    try {
      await action();
    } catch (e) {
      if (fallbackError && activeSession.current === sessionId) {
        setError(e instanceof Error ? e.message : fallbackError);
      }
    } finally {
      if (activeSession.current === sessionId) setSaving(false);
    }
  }, [sessionId]);

  const apply = useCallback(async (id: string) => {
    if (saving) return;
    if (id === 'auto-approve') {
      if (!autoApprove) return;
      if (autoApprove.loadError) { autoApprove.retry(); return; }
      if (!autoApprove.ready) return;
      await runSave(() => autoApprove.setEnabled(!autoApprove.enabled));
      return;
    }
    if (id === 'native-auto' || id === 'native-default') {
      await runSave(async () => {
        await api.setNativePermissionMode(sessionId, id === 'native-auto' ? 'auto' : 'default');
        const response = await api.getPermissionRules(sessionId);
        if (activeSession.current === sessionId) {
          setNativeMode(response.nativeMode?.mode ?? null);
          setNativePending(response.nativeMode?.pending ?? false);
        }
      }, 'failed to set native permission mode');
      return;
    }
    const target = PERMISSION_MODES.find((m) => m.id === id);
    if (!target) return;
    await runSave(async () => {
      await api.setPermissionRules(sessionId, target.rules);
      if (activeSession.current === sessionId) setRules(target.rules);
    }, 'failed to set permission mode');
  }, [autoApprove, runSave, saving, sessionId]);

  const entries = useMemo(
    () => buildPermissionEntries(activeRules, activeNativeMode, activeNativePending, autoApprove),
    [activeRules, activeNativeMode, activeNativePending, autoApprove],
  );

  const phone = useContext(PhoneSettingsContext);
  const sectionCount = new Set(entries.map((entry) => entry.section).filter(Boolean)).size;
  const displayError = error || autoApprove?.toggleError || '';

  if (activeRules === null && !autoApprove) return null;

  return (
    <>
      <PermissionModeButton modeId={modeId} label={modeLabel(activeRules, modeId, activeNativeMode, activeNativePending)} ariaLabel={buttonLabel} error={phone ? error : displayError} disabled={saving} onOpen={() => setPickerOpen(true)} />
      {!phone && saving && <span className="oc-permission-lock-status" role="status">Saving…</span>}
      {autoApprove && <PhoneAutoApproveRow autoApprove={autoApprove} saving={saving} onToggle={() => { void apply('auto-approve'); }} />}
      {pickerOpen && <PermissionModePicker
        entries={entries}
        sectioned={sectionCount > 1}
        isCurrent={(m) =>
          (activeRules !== null && m.id === modeId)
          || (m.id === 'auto-approve' && !!autoApprove?.readable && autoApprove.enabled)
          || (m.id === 'native-default' && activeNativeMode === 'auto')
        }
        onSelect={(id) => { void apply(id); }}
        onClose={() => setPickerOpen(false)}
      />}
      {!phone && autoApprove?.loadError && (
        <span className="oc-permission-lock-error" role="alert">
          Could not refresh auto-approve.{' '}
          <Button type="button" size="small" onClick={autoApprove.retry}>Retry auto-approve</Button>
        </span>
      )}
      {!phone && displayError && <div className="oc-permission-lock-error" role="alert">{displayError}</div>}
      {phone && error && !phone.permission && (
        <div className="oc-permission-lock-error" role="alert">
          {error}{' '}
          <Button type="button" size="small" onClick={() => setPickerOpen(true)}>Retry</Button>
        </div>
      )}
    </>
  );
}

/**
 * Permission mode for a conversation that does not exist yet. The pick is
 * applied by the backend at creation, before the first prompt; 'default'
 * keeps the owner/project defaults.
 */
export function DraftPermissionMode({ value, onChange, disabled }: {
  value: string; onChange: (id: string) => void; disabled?: boolean;
}) {
  const [pickerOpen, setPickerOpen] = useState(false);
  useEffect(() => {
    const open = () => setPickerOpen(true);
    window.addEventListener('oc-permission-mode-open', open);
    return () => window.removeEventListener('oc-permission-mode-open', open);
  }, []);
  const modeId = PERMISSION_MODES.some((m) => m.id === value) ? value : 'default';
  const label = PERMISSION_MODES.find((m) => m.id === modeId)?.label ?? 'Default';
  const entries = useMemo(() => modeEntries(PERMISSION_MODES), []);
  const select = (id: string) => {
    const target = PERMISSION_MODES.find((m) => m.id === id);
    if (!target) return;
    onChange(id);
  };
  return (
    <>
      <PermissionModeButton modeId={modeId} label={label} ariaLabel={`Permission mode: ${label}`} disabled={disabled} onOpen={() => setPickerOpen(true)} />
      {pickerOpen && <PermissionModePicker
        entries={entries}
        isCurrent={(m) => m.id === modeId}
        onSelect={select}
        onClose={() => setPickerOpen(false)}
      />}
    </>
  );
}

export type ModeEntry = PermissionMode & { value: string; iconClass: string; section?: string };
const modeEntries = (modes: (PermissionMode & { section?: string })[]): ModeEntry[] => modes.map((m) => ({ ...m, value: m.id, iconClass: permissionModeIconClass(m.id) }));

function modeLabel(
  activeRules: PermissionRule[] | null,
  modeId: string,
  activeNativeMode: string | null,
  activeNativePending: boolean,
) {
  if (activeRules === null) return '';
  const mode = PERMISSION_MODES.find((m) => m.id === modeId);
  const parts = [mode ? mode.label : 'Custom'];
  if (activeNativeMode === 'auto') parts.push(`native Auto${activeNativePending ? ' (next turn)' : ''}`);
  return parts.join(' + ');
}

function autoApproveStateLabel(autoApprove: UseAutoApproveResult) {
  if (autoApprove.loadError && !autoApprove.readable) return 'unavailable';
  if (!autoApprove.readable) return 'loading';
  return autoApprove.enabled ? 'on' : 'off';
}
function permissionButtonLabel(
  activeRules: PermissionRule[] | null,
  modeId: string,
  activeNativeMode: string | null,
  activeNativePending: boolean,
  autoApprove?: UseAutoApproveResult,
) {
  if (activeRules === null) {
    return `Auto-approve: ${autoApprove ? autoApproveStateLabel(autoApprove) : 'off'}`;
  }
  const parts = [modeLabel(activeRules, modeId, activeNativeMode, activeNativePending)];
  if (autoApprove?.readable && autoApprove.enabled) parts.push('Auto-approve');
  return `Permission mode: ${parts.join(' + ')}`;
}

function buildPermissionEntries(
  activeRules: PermissionRule[] | null,
  activeNativeMode: string | null,
  activeNativePending: boolean,
  autoApprove?: UseAutoApproveResult,
): ModeEntry[] {
  const modes: (PermissionMode & { section?: string })[] = [];
  if (activeRules !== null) {
    for (const m of PERMISSION_MODES) modes.push({ ...m, section: 'Ocman modes' });
  }
  if (autoApprove) {
    const state = autoApproveStateLabel(autoApprove);
    const stateTitle = state.charAt(0).toUpperCase() + state.slice(1);
    let description = "Use Ocman's AI reviewer for permission prompts in this session.";
    if (autoApprove.loadError) description = 'Could not refresh auto-approve. Select to retry.';
    else if (autoApprove.readOnlyReason) description = autoApprove.readOnlyReason;
    else if (!autoApprove.readable) description = 'Loading auto-approve status…';
    modes.push({ id: 'auto-approve', label: `Auto-approve: ${stateTitle}`, description, rules: [], section: 'Ocman reviewer' });
  }
  if (activeNativeMode !== null) {
    modes.push({
      id: activeNativeMode === 'auto' ? 'native-default' : 'native-auto',
      label: 'Native Auto',
      description: `${activeNativePending ? 'Applies on the next turn. ' : ''}Claude reviews tool calls. Ocman rules and auto-approval stay separate. Applies on next turn when idle; requires a supported model.`,
      rules: [],
      section: 'Platform modes',
    });
  }
  return modeEntries(modes);
}

function PermissionModeButton({ modeId, label, ariaLabel, error, disabled, onOpen }: {
  modeId: string; label: string; ariaLabel: string; error?: string; disabled?: boolean; onOpen: () => void;
}) {
  const phone = useContext(PhoneSettingsContext);
  const button = (
    <button
      type="button"
      className={`oc-permission-lock oc-permission-mode-${modeId || 'default'}`}
      title={error || ariaLabel}
      aria-label={ariaLabel}
      onClick={onOpen}
      disabled={disabled}
      data-testid="permission-mode-lock"
    >
      <i className={`bi ${permissionModeIconClass(modeId)}`} aria-hidden="true" />
    </button>
  );
  if (!phone) return button;
  // On a phone the toolbar only flags a mode that differs from the default.
  return <>
    {label && label !== 'Default' && button}
    {label && phone.permission && createPortal(<>
      <PhoneSettingsRow label="Permission mode" description="What needs your approval" value={label} name={`Permission mode: ${label}`}
        icon={<i className={`bi ${permissionModeIconClass(modeId)}`} />} disabled={disabled}
        onClick={() => { phone.close(); onOpen(); }} />
      {error && (
        <div className={phoneStyles.problem}>
          <span role="alert">{error}</span>{' '}
          <Button type="button" size="small" onClick={() => { phone.close(); onOpen(); }}>Retry</Button>
        </div>
      )}
    </>, phone.permission)}
  </>;
}

function PhoneAutoApproveRow({ autoApprove, saving, onToggle }: {
  autoApprove: UseAutoApproveResult; saving: boolean; onToggle: () => void;
}) {
  const phone = useContext(PhoneSettingsContext);
  if (!phone?.autoApprove) return null;
  const { enabled, ready, loadError, readOnlyReason, retry, toggleError } = autoApprove;
  return createPortal(<>
    <PhoneSettingsRow label="Auto-approve" description="An AI reviewer approves safe requests for you" icon={<i className="bi bi-shield-check" />}>
      <ToggleField label="Auto-approve" checked={enabled} disabled={!ready || saving} onChange={onToggle} />
    </PhoneSettingsRow>
    {(toggleError || readOnlyReason || loadError) && (
      <div className={phoneStyles.problem}>
        {toggleError && <span role="alert">{toggleError}</span>}
        {readOnlyReason && <span>{readOnlyReason}</span>}
        {loadError && <span role="alert">Could not refresh auto-approve. <Button type="button" size="small" onClick={retry}>Retry auto-approve</Button></span>}
      </div>
    )}
  </>, phone.autoApprove);
}

function permissionModeIconClass(id: string) {
  if (id === 'plan') return 'bi-book';
  if (id === 'auto-edit') return 'bi-pencil-square';
  if (id === 'yolo') return 'bi-exclamation-triangle';
  if (id === 'auto-approve') return 'bi-shield-check';
  return 'bi-lock';
}
