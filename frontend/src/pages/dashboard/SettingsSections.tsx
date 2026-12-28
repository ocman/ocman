/**
 * Section bodies for the Settings tab, extracted from SettingsTab so
 * that component stays within the size budget. Each section reads its
 * own store slices rather than taking them as props, keeping SettingsTab
 * a thin nav + layout shell.
 */
import { useState, useEffect, useRef } from 'react';
import { useSettingsRevision } from '../../lib/projectSettingsCache';
import { InlineAlert } from '../../components/InlineAlert';
import { SettingRow, SettingToggle, SettingNumber, SettingSelect } from '../../components/SettingRow';
import { useSettingSave } from '../../lib/useSaveStatus';
import { useUiStore } from '../../lib/uiStore';
import { api } from '../../lib/api';
import { enablePush, disablePush, pushSupported, pushSubscribed } from '../../lib/pushNotifications';
import { Button } from '../../components/Control';
import { AppBadgeSettings } from '../../components/AppBadgeSettings';
import { SnoozeSettings } from '../../components/SnoozeSettings';
import {
  notificationsSupported,
  requestNotificationPermission,
} from '../../lib/useNotificationNotify';

// ---------------------------------------------------------------------------
// Notifications
// ---------------------------------------------------------------------------

export function NotificationsSection() {
  const notificationsEnabled = useUiStore((s) => s.notificationsEnabled);
  const setNotificationsEnabled = useUiStore((s) => s.setNotificationsEnabled);
  const bellEnabled = useUiStore((s) => s.bellEnabled);
  const setBellEnabled = useUiStore((s) => s.setBellEnabled);
  const notifSave = useSettingSave();
  const bellSave = useSettingSave();
  const [backgroundEnabled, setBackgroundEnabled] = useState<boolean | null>(null);
  const [notificationError, setNotificationError] = useState('');
  useEffect(() => { void pushSubscribed().then(setBackgroundEnabled).catch(() => setBackgroundEnabled(false)); }, []);

  async function registerPush() {
    setNotificationError('');
    try {
      await enablePush();
      setBackgroundEnabled(true);
    } catch (error) {
      setNotificationError(error instanceof Error ? error.message : 'Could not enable background notifications. Retry.');
      throw error;
    }
  }

  // System notification state. Tracked locally so we can re-render when
  // permission changes (the browser API has no event for that, so we
  // read it on mount and update after a request).
  const [notifPermission, setNotifPermission] = useState<NotificationPermission | 'unsupported'>(
    () => (notificationsSupported() ? Notification.permission : 'unsupported'),
  );
  const notifSupported = notifPermission !== 'unsupported';
  const notifBlocked = notifPermission === 'denied';

  async function handleNotificationsToggle(want: boolean) {
    if (!want) {
      try {
        await disablePush();
        setNotificationError('');
      } catch (error) {
        setBackgroundEnabled(await pushSubscribed());
        setNotificationError(error instanceof Error ? error.message : 'Could not disable notifications. Retry.');
        throw error;
      }
      setBackgroundEnabled(false);
      setNotificationsEnabled(false);
      return;
    }
    // Turning on: ensure permission is granted first. If the user
    // previously denied it, the browser won't re-prompt — surface that
    // explicitly so the toggle doesn't silently fail.
    if (notifPermission === 'granted') {
      if (pushSupported()) await registerPush();
      setNotificationsEnabled(true);
      return;
    }
    const result = await requestNotificationPermission();
    setNotifPermission(result);
    if (result === 'granted' && pushSupported()) await registerPush();
    setNotificationsEnabled(result === 'granted');
  }

  return (
    <>
      <SettingRow
        setting="system-notifications"
        desc={notificationError || (!notifSupported
          ? 'Use HTTPS and a browser with notification support. On iPhone/iPad, add ocman to your Home Screen and open it there.'
          : notifBlocked
            ? 'Notifications are blocked by your browser. Allow them in your browser\u2019s site settings to enable this option.'
            : 'Alerts for session completion and input requests. Enable on each device to receive them while the app is closed. On iPhone/iPad, install ocman on your Home Screen first.')}
      >
        <SettingToggle
          ariaLabel="System notifications"
          checked={notificationsEnabled && notifPermission === 'granted'}
          disabled={!notifSupported || notifBlocked || notifSave.state === 'saving'}
          save={notifSave}
          onSave={(next) => handleNotificationsToggle(next)}
        />
        {notificationsEnabled && notifPermission === 'granted' && pushSupported() && backgroundEnabled === false && (
          <Button size="small" disabled={notifSave.state === 'saving'} onClick={() => { void notifSave.track(registerPush).catch(() => {}); }}>Enable background alerts</Button>
        )}
      </SettingRow>
      <SettingRow setting="bell-sound">
        <SettingToggle
          ariaLabel="Bell sound"
          checked={bellEnabled}
          save={bellSave}
          onSave={(next) => setBellEnabled(next)}
        />
      </SettingRow>
      <AppBadgeSettings />
    </>
  );
}

// ---------------------------------------------------------------------------
// Sessions
// ---------------------------------------------------------------------------

function PromptSuggestionsSetting() {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const save = useSettingSave();
  const saving = save.state === 'saving';
  const revision = useSettingsRevision();
  // Another client can change this while Settings is open. A read started
  // before a save is dropped, and the save's end starts a new one.
  useEffect(() => {
    if (saving) return;
    const ctrl = new AbortController();
    api.getPromptSuggestions(ctrl.signal)
      .then((setting) => { if (!ctrl.signal.aborted) { setEnabled(setting.enabled); setFailed(false); } })
      .catch(() => { if (!ctrl.signal.aborted) setFailed(true); });
    return () => ctrl.abort();
  }, [attempt, revision, saving]);
  return (
    <SettingRow setting="prompt-suggestions">
      {failed && <InlineAlert onRetry={() => setAttempt((n) => n + 1)}>Could not load this setting.</InlineAlert>}
      <SettingToggle ariaLabel="Suggested prompts" checked={enabled === true}
        disabled={enabled === null || saving} save={save}
        onSave={async (next) => setEnabled((await api.setPromptSuggestions(next)).enabled)} />
    </SettingRow>
  );
}

export function ConversationSection() {
  const compactToolCalls = useUiStore((s) => s.compactToolCalls);
  const setCompactToolCalls = useUiStore((s) => s.setCompactToolCalls);
  const collapseAgentActivity = useUiStore((s) => s.collapseAgentActivity);
  const setCollapseAgentActivity = useUiStore((s) => s.setCollapseAgentActivity);
  const activitySave = useSettingSave();
  const save = useSettingSave();
  const showMessageMetadata = useUiStore((s) => s.showMessageMetadata);
  const setShowMessageMetadata = useUiStore((s) => s.setShowMessageMetadata);
  const messageMetadataSave = useSettingSave();
  const showLinkPreviewCards = useUiStore((s) => s.showLinkPreviewCards);
  const setShowLinkPreviewCards = useUiStore((s) => s.setShowLinkPreviewCards);
  const previewCardsSave = useSettingSave();
  return (
    <>
    <SettingRow setting="compact-tool-calls">
      <SettingToggle
        ariaLabel="Compact tool calls"
        checked={compactToolCalls}
        save={save}
        onSave={setCompactToolCalls}
      />
    </SettingRow>
    <SettingRow setting="collapse-agent-activity">
      <SettingToggle ariaLabel="Collapse agent activity" checked={collapseAgentActivity}
        save={activitySave} onSave={setCollapseAgentActivity} />
    </SettingRow>
    <SettingRow setting="message-metadata">
      <SettingToggle ariaLabel="Show metadata between message sections" checked={showMessageMetadata}
        save={messageMetadataSave} onSave={setShowMessageMetadata} />
    </SettingRow>
    <SettingRow setting="conversation-link-previews">
      <SettingToggle ariaLabel="Show full link preview cards" checked={showLinkPreviewCards}
        save={previewCardsSave} onSave={setShowLinkPreviewCards} />
    </SettingRow>
    <PromptSuggestionsSetting />
    </>
  );
}

export function SessionsSection() {
  const dashboardTimeRangeDefault = useUiStore((s) => s.dashboardTimeRangeDefault);
  const setDashboardTimeRangeDefault = useUiStore((s) => s.setDashboardTimeRangeDefault);
  const sidebarRecentHours = useUiStore((s) => s.sidebarRecentHours);
  const setSidebarRecentHours = useUiStore((s) => s.setSidebarRecentHours);
  const timeRangeSave = useSettingSave();
  const recentSave = useSettingSave();
  const [autoArchive, setAutoArchive] = useState({ enabled: true, ttlDays: 7 });
  const [autoArchiveLoaded, setAutoArchiveLoaded] = useState(false);
  const autoArchiveToggleSave = useSettingSave();
  const autoArchiveTTLSave = useSettingSave();
  useEffect(() => {
    const ctrl = new AbortController();
    api
      .getAutoArchiveSettings(ctrl.signal)
      .then((loaded) => { savedAutoArchive.current = loaded; setAutoArchive(loaded); })
      .catch(() => { /* best-effort; keep defaults */ })
      .finally(() => {
        if (!ctrl.signal.aborted) setAutoArchiveLoaded(true);
      });
    return () => ctrl.abort();
  }, []);

  // Both fields share one record. Leaving the days field saves it, so a click on
  // the toggle can follow while that save runs: write in order, never block it.
  const savedAutoArchive = useRef(autoArchive);
  const autoArchiveWrites = useRef<Promise<unknown>>(Promise.resolve());
  const saveAutoArchive = (patch: { enabled: boolean } | { ttlDays: number }) => {
    setAutoArchive((current) => ({ ...current, ...patch }));
    const write = autoArchiveWrites.current.then(async () => {
      const saved = savedAutoArchive.current;
      const next = { ...saved, ...patch };
      try {
        await api.setAutoArchiveSettings(next);
        savedAutoArchive.current = next;
      } catch (err) {
        setAutoArchive((current) => ({ ...current, ...('enabled' in patch ? { enabled: saved.enabled } : { ttlDays: saved.ttlDays }) }));
        throw err;
      }
    });
    autoArchiveWrites.current = write.catch(() => {});
    return write;
  };

  return (
    <>
      <SettingRow setting="start-screen-time-range">
        <SettingNumber
          ariaLabel="Start screen time range in days"
          unit="days"
          min={1}
          max={365}
          value={Math.round((dashboardTimeRangeDefault / 24) * 10) / 10}
          parse={(raw) => raw * 24}
          save={timeRangeSave}
          onSave={(next) => setDashboardTimeRangeDefault(next)}
        />
      </SettingRow>
      <SettingRow setting="recent-sessions-window">
        <SettingNumber
          ariaLabel="Recent sessions window in days"
          unit="days"
          min={1}
          max={365}
          value={Math.round((sidebarRecentHours / 24) * 10) / 10}
          parse={(raw) => raw * 24}
          save={recentSave}
          onSave={(next) => setSidebarRecentHours(next)}
        />
      </SettingRow>
      <SettingRow setting="auto-archive">
        <SettingToggle
          ariaLabel="Automatically archive inactive sessions and projects"
          checked={autoArchive.enabled}
          disabled={!autoArchiveLoaded || autoArchiveToggleSave.state === 'saving'}
          save={autoArchiveToggleSave}
          onSave={(enabled) => saveAutoArchive({ enabled })}
        />
      </SettingRow>
      {/* A days save still running or failed when the toggle goes off stays in view. */}
      {autoArchiveLoaded && (autoArchive.enabled || autoArchiveTTLSave.state !== 'idle') && (
        <SettingRow setting="auto-archive-after">
          <SettingNumber
            ariaLabel="Archive inactive sessions and projects after days"
            unit="days"
            min={1}
            max={3650}
            value={autoArchive.ttlDays}
            disabled={autoArchiveTTLSave.state === 'saving'}
            save={autoArchiveTTLSave}
            onSave={(ttlDays) => saveAutoArchive({ ttlDays })}
          />
        </SettingRow>
      )}
      <ArchiveResurfaceSetting />
      <SnoozeSettings />
    </>
  );
}

function ArchiveResurfaceSetting() {
  const [mode, setMode] = useState('halt');
  const [loaded, setLoaded] = useState(false);
  const save = useSettingSave();
  useEffect(() => {
    const ctrl = new AbortController();
    api.getArchiveResurface(ctrl.signal).then((value) => {
      setMode(value.mode);
      setLoaded(true);
    }).catch(() => { /* Keep disabled until the saved preference is known. */ });
    return () => ctrl.abort();
  }, []);
  return (
    <SettingRow setting="archive-resurface">
      <SettingSelect
        ariaLabel="Show archived sessions again"
        placeholder="Session halts (default)"
        searchLabel="Search archive behavior"
        value={mode}
        options={[
          { value: 'activity', label: 'Any activity' },
          { value: 'halt', label: 'Session halts (default)' },
        ]}
        disabled={!loaded || save.state === 'saving'}
        save={save}
        onSave={async (next) => {
          const result = await api.setArchiveResurface(next);
          setMode(result.mode);
        }}
      />
    </SettingRow>
  );
}
