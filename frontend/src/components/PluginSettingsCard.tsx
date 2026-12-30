import { createPortal } from 'react-dom';
import type { PluginSettingsView } from './PluginSettingsDrawer';
import { hasConversationCapability, type PluginRegistration } from '../lib/plugins';
import { useConfirm } from '../lib/useConfirm';
import { usePluginManagement, type PluginManagement } from '../lib/usePluginManagement';
import { SettingRow } from './SettingRow';
import { PluginConfiguration } from './PluginConfiguration';
import { PluginDeliveryBacklog } from './PluginDeliveryBacklog';
import { PluginAgentTools, PluginAgentToolsDisclosure } from './PluginAgentTools';
import { PluginLogs } from './PluginLogs';
import { Button, ButtonGroup } from './Control';
import { Modal } from './Modal';
import { ModalFooter } from './ModalFooter';
import { ModalHeader } from './ModalHeader';
import styles from './PluginSettingsCard.module.css';

const UI_GRANT = 'ui.app';
const NOTICE_GRANT = 'notice.toast';

function PluginGrants({ grants, label }: { grants?: string[] | null; label: string }) {
  if (!grants?.length) return <span className={styles.emptyGrants}>None</span>;
  return <ul className={styles.grants} aria-label={label}>
    {grants.map((grant) => <li key={grant}><code>{grant}</code></li>)}
  </ul>;
}

function PluginMetadata({ plugin: p, showGrants }: { plugin: PluginRegistration; showGrants: boolean }) {
  const d = p.description;
  return <>
    <SettingRow label="Immutable ID"><code>{d.id}</code></SettingRow>
    <SettingRow label="Version">{d.version}</SettingRow>
    <SettingRow label="Checksum" block><code className={styles.checksum}>{p.checksum}</code></SettingRow>
    <SettingRow label="Capabilities">{d.capabilities?.map((c) => `${c.name} v${c.version.major}.${c.version.minor}`).join(', ') || 'None'}</SettingRow>
    <SettingRow label="Execution scope">{d.scope}</SettingRow>
    {d.ui && <SettingRow label="Interface" block>In-app UI · @ocman/plugin-ui {d.ui.sdk}</SettingRow>}
    {showGrants && <>
      <SettingRow label="Requested grants" block><PluginGrants grants={d.requestedGrants} label="Requested grants" /></SettingRow>
      <SettingRow label="Current grants" block><PluginGrants grants={p.grants} label="Current grants" /></SettingRow>
    </>}
    <SettingRow label="Status">{p.enabled ? 'Enabled' : 'Disabled'} · {p.health.status}{p.removed ? ' · Executable removed' : ''}</SettingRow>
    <SettingRow label="Restart count">{p.health.restartCount}</SettingRow>
    <SettingRow label="Last error" block>{p.health.lastError || 'None'}</SettingRow>
    {d.settings?.filter((s) => s.secret).map((s) => <SettingRow key={s.key} label={`${s.label} secret`}>
      {p.configuration.secrets?.[s.key] ? 'Configured' : 'Not configured'}
    </SettingRow>)}
  </>;
}

/** In-app plugin UI is code running inside ocman, not data ocman renders. */
function PluginUIDisclosure({ plugin: p, owner }: { plugin: PluginRegistration; owner: string }) {
  if (!p.description.ui) return null;
  const index = p.description.ui.exposes.index;
  return <div role="note" aria-label="Plugin interface disclosure">
    <p><strong>This plugin runs UI code with your ocman session.</strong> Approving <code>{UI_GRANT}</code> loads its interface into ocman, where it can do anything you can do in ocman.</p>
    {index && <p>Approved interface bundle SHA-256: <code className={styles.checksum}>{index.sha256}</code></p>}
    {owner !== 'local' && <p>Plugins on remote owners keep their declarative views. Their interface is not loaded in this version.</p>}
  </div>;
}

/** Notices reach every page, so say what the plugin can and cannot put there. */
function PluginNoticeDisclosure({ plugin: p, owner }: { plugin: PluginRegistration; owner: string }) {
  if (!p.description.requestedGrants?.includes(NOTICE_GRANT)) return null;
  return <div role="note" aria-label="Plugin notice disclosure">
    <p><strong>This plugin can show persistent notices on every ocman page.</strong> Approving <code>{NOTICE_GRANT}</code> lets its backend publish up to three notices with a short plain-text title and description. They stay until the plugin clears them; you can dismiss one in your browser.</p>
    <p>Notice buttons can only run actions the plugin already declared, with their usual confirmation. Notices cannot contain links, open pages or run code.{owner !== 'local' && ' Notices from remote owners show text only.'}</p>
  </div>;
}

function PluginApproval({ plugin: p, owner, management }: { plugin: PluginRegistration; owner: string; management: PluginManagement }) {
  const { busy, error, review, setReview, mutate } = management;
  if (!review) return null;
  const d = p.description;
  const enabling = review === 'enable';
  const title = enabling ? 'Review grants before enabling' : 'Review grants';
  const close = () => setReview(null);

  return createPortal(<Modal label={title} onClose={close} canClose={!busy}>
    <ModalHeader title={title} description={d.name} onClose={close} canClose={!busy} closeLabel="Close approval" />
    <div className={styles.review}>
      <p>This native executable runs on {owner} with {d.scope} scope.</p>
      <p>Approve checksum <code className={styles.reviewChecksum}>{p.checksum}</code> and these requested grants:</p>
      {d.requestedGrants?.length ? <PluginGrants grants={d.requestedGrants} label="Grants to approve" /> : <p>No grants requested.</p>}
      <PluginAgentToolsDisclosure plugin={p} owner={owner} />
      <PluginUIDisclosure plugin={p} owner={owner} />
      <PluginNoticeDisclosure plugin={p} owner={owner} />
    </div>
    {error && <p role="alert">{error}</p>}
    {busy && <p role="status">{enabling ? 'Enabling plugin…' : 'Updating grants…'}</p>}
    <ModalFooter label="Plugin approval actions">
      <Button type="button" data-autofocus="" disabled={busy} onClick={close}>Cancel approval</Button>
      <Button type="button" variant="accent" disabled={busy} onClick={() => { void mutate(review, { ...(enabling ? { approval: p.approval } : {}), grants: d.requestedGrants ?? [] }); }}>
        {enabling ? 'Approve grants and enable' : 'Approve grants'}
      </Button>
    </ModalFooter>
  </Modal>, document.body);
}

type Props = {
  plugin: PluginRegistration; owner: string; refresh: () => Promise<void>;
  view?: PluginSettingsView; onDirtyChange?: (dirty: boolean) => void;
  onCancel?: () => void;
  onOpenSettings?: () => void;
};

export function PluginSettingsCard(props: Props) {
  const management = usePluginManagement(props.plugin, props.owner, props.refresh, props.onOpenSettings);
  return <PluginSettingsContent {...props} management={management} />;
}

function DeletePluginButton({ plugin, owner, management }: { plugin: PluginRegistration; owner: string; management: PluginManagement }) {
  const confirm = useConfirm();
  const { name } = plugin.description;
  async function remove() {
    if (await confirm({
      title: `Delete ${name}?`,
      description: `This permanently deletes the executable, settings, secrets, grants, and private data for ${name} on ${owner}. Any running plugin process will stop.`,
      confirmLabel: 'Delete plugin',
      destructive: true,
    })) await management.mutate('delete', { approval: plugin.approval });
  }
  return <Button type="button" size="small" variant="danger" disabled={plugin.health.status === 'conflict'} onClick={() => void remove()}>
    {management.pendingAction === 'delete' ? 'Deleting…' : 'Delete plugin'}
  </Button>;
}

export function PluginSettingsContent({ plugin: p, owner, view = 'permissions', onDirtyChange, onCancel, onOpenSettings, management }: Omit<Props, 'refresh'> & { management: PluginManagement }) {
  const { busy, error, review, setReview, requestEnable, configurationAttempt, configurationSaved, configurationFocus, configurationRequested, enableNeedsConfiguration, pendingAction, remove, setRemove, mutate } = management;
  const d = p.description;
  const confirm = useConfirm();
  async function uninstall() {
    if (await confirm({ title: `Uninstall ${d.name}?`, description: `This deletes the ${d.name} executable from ${owner}. Its settings and data are kept until you remove them.`, confirmLabel: 'Uninstall plugin', destructive: true })) await mutate('uninstall');
  }
  const blocked = p.removed || p.health.status === 'conflict';
  const permissions = view === 'permissions';
  const diagnostics = view === 'diagnostics';
  const configuration = view === 'settings' || (!onOpenSettings && configurationRequested);

  return <section aria-label={`${d.name} plugin`}>
    {diagnostics && p.health.lastError && <div className={styles.healthError}><i className="bi bi-exclamation-triangle" aria-hidden="true" /><div>
      <strong>Plugin reported an error</strong><p>{p.health.lastError}</p>
      {onOpenSettings && <Button type="button" size="small" disabled={busy} onClick={onOpenSettings}>Open settings</Button>}
    </div></div>}
    {permissions && !review && <>
      <SettingRow label="Execution scope">{d.scope}</SettingRow>
      <SettingRow label="Requested grants" block><PluginGrants grants={d.requestedGrants} label="Requested grants" /></SettingRow>
      <SettingRow label="Current grants" block><PluginGrants grants={p.grants} label="Current grants" /></SettingRow>
      {d.ui && <SettingRow label="Interface" block>In-app UI · @ocman/plugin-ui {d.ui.sdk}</SettingRow>}
    </>}
    {configurationSaved && <p role="status">Configuration saved.</p>}
    {error && !configuration && !review && <p role="alert">{error}</p>}
    <fieldset disabled={busy} className={styles.management} aria-label={`${view} for ${d.name}`}>
      {(permissions || diagnostics) && <SettingRow label={diagnostics ? 'Recovery' : 'Lifecycle'} block>
        <ButtonGroup label="Plugin lifecycle actions">
          {permissions && <>
            <Button type="button" size="small" variant="accent" disabled={p.enabled || blocked} onClick={requestEnable}>Enable</Button>
            <Button type="button" size="small" disabled={blocked || !d.requestedGrants?.some((grant) => !p.grants?.includes(grant))} onClick={() => setReview('grants')}>Grant permissions</Button>
            <Button type="button" size="small" disabled={!p.enabled} onClick={() => { void mutate('disable'); }}>Disable</Button>
          </>}
          {diagnostics && <>
            <Button type="button" size="small" disabled={!p.enabled || blocked} onClick={() => { void mutate('retry'); }}>Retry</Button>
            <Button type="button" size="small" disabled={!p.enabled || blocked} onClick={() => { void mutate('restart'); }}>Restart</Button>
          </>}
          {permissions && <>
            <Button type="button" size="small" variant="danger" disabled={!p.grants?.length} onClick={() => { void mutate('grants', { grants: [] }); }}>Revoke grants</Button>
            <Button type="button" size="small" variant="danger" disabled={p.enabled || blocked} onClick={() => void uninstall()}>Uninstall</Button>
            <DeletePluginButton plugin={p} owner={owner} management={management} />
            <Button type="button" size="small" variant="danger" disabled={p.enabled} onClick={() => setRemove(true)}>Remove data</Button>
          </>}
        </ButtonGroup>
      </SettingRow>}
      {configuration && <PluginConfiguration key={`${configurationAttempt}:${JSON.stringify(p.configuration)}`} plugin={p}
        onDirtyChange={onDirtyChange} onCancel={onCancel} error={review ? '' : error} saving={pendingAction === 'configuration'} busy={busy}
        focusRequest={configurationFocus} enableNeedsConfiguration={enableNeedsConfiguration} save={(input) => mutate('configuration', input)} />}
      {permissions && remove && <SettingRow label="Permanently remove plugin data" block>
        <p>Delete configuration, secrets, grants, and private data for {d.id} on {owner}. This cannot be undone. The executable is not deleted.</p>
        <ButtonGroup label="Plugin removal actions">
          <Button type="button" variant="danger" onClick={() => { void mutate('remove-data'); }}>Confirm permanent removal</Button>
          <Button type="button" onClick={() => setRemove(false)}>Cancel removal</Button>
        </ButtonGroup>
      </SettingRow>}
      {diagnostics && hasConversationCapability(p) && <PluginDeliveryBacklog plugin={p} owner={owner} />}
      {permissions && <PluginAgentTools plugin={p} owner={owner} />}
    </fieldset>
    {diagnostics && <>
      <dl className={styles.healthSummary}><div><dt>Status</dt><dd>{p.health.status}</dd></div><div><dt>Restart count</dt><dd>{p.health.restartCount}</dd></div></dl>
      <PluginLogs owner={owner} pluginId={d.id} />
      <details className={styles.technical}><summary>Technical details</summary><PluginMetadata plugin={p} showGrants={!review} /></details>
    </>}
    <PluginApproval plugin={p} owner={owner} management={management} />
  </section>;
}
