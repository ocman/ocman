import { lazy, Suspense, useCallback, useContext, useEffect, useMemo, useRef, useState, type ComponentProps } from 'react';
import { createPortal } from 'react-dom';
import { api, type PermissionRule } from '../lib/api';
import { classifyPermissionMode, PERMISSION_MODES, type PermissionMode } from '../lib/permissionModes';
import { ErrorBoundary, ErrorFallback } from './ErrorBoundary';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { PhoneSettingsContext } from './assistant/phoneSettingsContext';
import { PhoneSettingsRow } from './assistant/PhoneSettingsRow';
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
 * and lets the user switch between presets. Renders only when the caller has already gated
 * on caps.permissionRules and a live connection.
 */
export function PermissionModeLock({ sessionId }: { sessionId: string }) {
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
    setError('');
  }

  useEffect(() => {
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
  }, [sessionId]);

  useEffect(() => {
    const open = () => setPickerOpen(true);
    window.addEventListener('oc-permission-mode-open', open);
    return () => window.removeEventListener('oc-permission-mode-open', open);
  }, []);

  const modeId = rules === null ? '' : classifyPermissionMode(rules);
  const mode = PERMISSION_MODES.find((m) => m.id === modeId);
  const rulesLabel = mode ? mode.label : 'Custom';
  const label = nativeMode === 'auto' ? `${rulesLabel} + native Auto${nativePending ? ' (next turn)' : ''}` : rulesLabel;

  const apply = useCallback(async (id: string) => {
    if (id === 'native-auto' || id === 'native-default') {
      if (saving) return;
      setSaving(true);
      setError('');
      try {
        const next = id === 'native-auto' ? 'auto' : 'default';
        await api.setNativePermissionMode(sessionId, next);
        const response = await api.getPermissionRules(sessionId);
        if (activeSession.current === sessionId) {
          setNativeMode(response.nativeMode?.mode ?? null);
          setNativePending(response.nativeMode?.pending ?? false);
        }
      } catch (e) {
        if (activeSession.current === sessionId) setError(e instanceof Error ? e.message : 'failed to set native permission mode');
      } finally { setSaving(false); }
      return;
    }
    const target = PERMISSION_MODES.find((m) => m.id === id);
    if (!target || saving) return;
    setSaving(true);
    setError('');
    try {
      await api.setPermissionRules(sessionId, target.rules);
      setRules(target.rules);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'failed to set permission mode');
    } finally {
      setSaving(false);
    }
  }, [saving, sessionId]);

  const entries = useMemo(
    () => {
      const modes = [...PERMISSION_MODES];
      if (nativeMode !== null) modes.push({
        id: nativeMode === 'auto' ? 'native-default' : 'native-auto',
        label: 'Native Auto',
        description: `${nativePending ? 'Applies on the next turn. ' : ''}Claude reviews tool calls. Ocman rules and auto-approval stay separate. Applies on next turn when idle; requires a supported model.`,
        rules: [],
      });
      return modeEntries(modes);
    },
    [nativeMode, nativePending],
  );

  if (rules === null) return null;

  return (
    <>
      <PermissionModeButton modeId={modeId} label={label} error={error} disabled={saving} onOpen={() => setPickerOpen(true)} />
      {pickerOpen && <PermissionModePicker
        entries={entries}
        sectioned={nativeMode !== null}
        isCurrent={(m) => m.id === modeId || (m.id === 'native-default' && nativeMode === 'auto')}
        onSelect={(id) => { void apply(id); }}
        onClose={() => setPickerOpen(false)}
      />}
      {error && <div className="oc-permission-lock-error">{error}</div>}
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
      <PermissionModeButton modeId={modeId} label={label} disabled={disabled} onOpen={() => setPickerOpen(true)} />
      {pickerOpen && <PermissionModePicker
        entries={entries}
        isCurrent={(m) => m.id === modeId}
        onSelect={select}
        onClose={() => setPickerOpen(false)}
      />}
    </>
  );
}

export type ModeEntry = PermissionMode & { value: string; iconClass: string };
const modeEntries = (modes: PermissionMode[]): ModeEntry[] => modes.map((m) => ({ ...m, value: m.id, iconClass: permissionModeIconClass(m.id) }));

function PermissionModeButton({ modeId, label, error, disabled, onOpen }: {
  modeId: string; label: string; error?: string; disabled?: boolean; onOpen: () => void;
}) {
  const phone = useContext(PhoneSettingsContext);
  const button = (
    <button
      type="button"
      className={`oc-permission-lock oc-permission-mode-${modeId || 'default'}`}
      title={error || `Permission mode: ${label}`}
      aria-label={`Permission mode: ${label}`}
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
    {label !== 'Default' && button}
    {phone.permission && createPortal(
      <PhoneSettingsRow label="Permission mode" description="What needs your approval" value={label} name={`Permission mode: ${label}`}
        icon={<i className={`bi ${permissionModeIconClass(modeId)}`} />} disabled={disabled}
        onClick={() => { phone.close(); onOpen(); }} />, phone.permission)}
  </>;
}

function permissionModeIconClass(id: string) {
  if (id === 'plan') return 'bi-book';
  if (id === 'auto-edit') return 'bi-pencil-square';
  if (id === 'yolo') return 'bi-exclamation-triangle';
  return 'bi-lock';
}
