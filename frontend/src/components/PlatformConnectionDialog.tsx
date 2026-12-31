import { useRef, useState } from 'react';
import type { ConnectionCheck, ConnectionInput, ConnectionPlatform, PlatformConnection } from '../lib/platformConnections';
import { connectionStartingHint, connectionStatusLabel } from '../lib/platformConnections';
import { useUnsavedChangesGuard } from '../lib/useUnsavedChangesGuard';
import { Button, CheckboxField, SelectField, TextField } from './Control';
import { CopyButton } from './CopyButton';
import { InlineAlert } from './InlineAlert';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { ModalFooter } from './ModalFooter';
import { PlatformLogo } from './PlatformBadge';
import { SearchSelect } from './SearchSelect';
import styles from './PlatformConnections.module.css';

type Props = {
  initialPlatform?: ConnectionPlatform;
  recoveredInput?: ConnectionInput;
  onAbandon?: () => Promise<void>;
  platforms: ConnectionPlatform[];
  connections: PlatformConnection[];
  connection?: PlatformConnection;
  onCheck: (input: ConnectionInput) => Promise<ConnectionCheck>;
  onSave: (input: ConnectionInput, id?: string) => Promise<void>;
  onClose: () => void;
};

function initialInput(connection: PlatformConnection | undefined, platform?: ConnectionPlatform): ConnectionInput {
  return {
    kind: connection?.kind ?? platform?.id ?? '',
    name: connection?.name ?? platform?.label ?? '',
    configuration: connection?.configuration ?? 'existing',
    directory: connection?.directory ?? '',
    enabled: connection?.enabled ?? true,
  };
}

function saveLabel(editing: boolean, check: ConnectionCheck | null) {
  if (editing) return 'Save changes';
  if (!check) return 'Check setup';
  return check.status === 'ready' ? 'Add connection' : 'Save for later';
}

function setupKey(input: ConnectionInput) {
  return JSON.stringify([input.kind, input.configuration, input.directory.trim()]);
}

export function PlatformConnectionDialog({ platforms, connections, connection, initialPlatform, recoveredInput, onAbandon, onCheck, onSave, onClose }: Props) {
  const [initial] = useState(() => !connection && recoveredInput ? recoveredInput : initialInput(connection, initialPlatform));
  const [input, setInput] = useState<ConnectionInput>(initial);
  const autofillName = useRef(!initial.name.trim() || (!!initialPlatform && !recoveredInput));
  const [check, setCheck] = useState<ConnectionCheck | null>(null);
  const [operation, setOperation] = useState<'checking' | 'saving' | null>(null);
  const busy = operation !== null;
  const lock = useRef(false);
  const reservation = useRef<string | undefined>(initial.reservationId);
  const [error, setError] = useState('');
  const platform = platforms.find(value => value.id === input.kind);
  const starting = !!connection && connections.some(row => row.id === connection.id && row.enabled && row.status === 'starting');
  const dirty = JSON.stringify(input) !== JSON.stringify(initial);
  const { confirmDiscard } = useUnsavedChangesGuard(dirty);
  const duplicate = connections.some(value => value.id !== connection?.id && value.name.toLocaleLowerCase() === input.name.trim().toLocaleLowerCase());
  const valid = !!platform && !!input.name.trim() && !duplicate &&
    (input.configuration !== 'specific' || !!platform.supportsSpecific && !!input.directory.trim());
  async function close() {
    if (lock.current || !await confirmDiscard()) return;
    try { await onAbandon?.(); onClose(); }
    catch { setError('Could not cancel setup. Retry when the owner is connected.'); }
  }

  function update(patch: Partial<ConnectionInput>) {
    if (patch.name !== undefined) autofillName.current = !patch.name.trim();
    if (patch.kind && autofillName.current) {
      patch = { ...patch, name: platforms.find(item => item.id === patch.kind)?.label ?? '' };
    }
    if (setupKey({ ...input, ...patch }) !== setupKey(input)) {
      reservation.current = undefined;
      patch = { ...patch, reservationId: undefined };
    }
    setInput(value => ({ ...value, ...patch }));
    setCheck(null);
    setError('');
  }

  function requestInput(): ConnectionInput {
    const value = { ...input, name: input.name.trim(), directory: input.directory.trim() };
    delete value.reservationId;
    return reservation.current ? { ...value, reservationId: reservation.current } : value;
  }

  async function checkSetup(value: ConnectionInput) {
    const result = await onCheck(connection ? { ...value, connectionId: connection.id } : value);
    if (value.reservationId && result.reservationId !== value.reservationId) {
      setCheck(null);
      throw new Error('The setup reservation changed. Retry the check or close this dialog and start again.');
    }
    reservation.current = result.reservationId;
    // Startup progress comes from the live inventory, not this check snapshot.
    setCheck(result.status === 'starting' ? null : result);
  }

  async function submit() {
    if (lock.current || !valid) return;
    lock.current = true;
    setOperation(connection || check ? 'saving' : 'checking');
    setError('');
    try {
      const value = requestInput();
      if (connection || check) {
        // Account/status observations are not client-authoritative save fields.
        await onSave(value, connection?.id);
        onClose();
      } else await checkSetup(value);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save platform connection. Try again.');
    } finally { lock.current = false; setOperation(null); }
  }

  async function inspect() {
    if (lock.current || !valid) return;
    lock.current = true;
    setOperation('checking');
    setError('');
    try { await checkSetup(requestInput()); }
    catch (err) { setError(err instanceof Error ? err.message : 'Could not check connection setup. Try again.'); }
    finally { lock.current = false; setOperation(null); }
  }

  const title = connection ? 'Edit connection' : 'Add connection';
  return <Modal label={title} onClose={() => { void close(); }} canClose={!busy}>
    <ModalHeader title={title}
      description={check ? undefined : connection ? 'Renaming a connection does not move its sessions or change its account.' : 'Connect a coding tool. Add it again to keep work and personal accounts separate.'}
      onClose={() => { void close(); }} closeLabel="Close connection setup" canClose={!busy} />
    <form onSubmit={event => { event.preventDefault(); void submit(); }}>
      <div className={styles.form}>
        {!connection && <ol className={styles.steps} aria-label="Setup progress">
          <li aria-current={!check ? 'step' : undefined}>1. Configure</li>
          <li aria-current={check ? 'step' : undefined}>2. Check setup</li>
        </ol>}
        {!check ? <ConnectionFields input={input} platform={platform} platforms={platforms} editing={!!connection} duplicate={duplicate} busy={busy} update={update} />
          : <ConnectionCheckResult input={input} platform={platform} check={check} editing={!!connection} />}
        {starting && <p className={styles.note} role="status">{connectionStartingHint}</p>}
        {error && <InlineAlert>{error}</InlineAlert>}
      </div>
      <ModalFooter label="Connection setup actions">
        <Button type="button" onClick={() => { void close(); }} disabled={busy}>Cancel</Button>
        {check && <Button type="button" onClick={() => setCheck(null)} disabled={busy}>Back</Button>}
        {(connection || check) && <Button type="button" variant={check && check.status !== 'ready' ? 'accent' : 'default'} disabled={!valid || busy || starting} onClick={() => { void inspect(); }}>{check ? 'Check again' : 'Check setup'}</Button>}
        <Button type="submit" variant={check && check.status !== 'ready' ? 'default' : 'accent'} disabled={!valid || busy} aria-busy={busy}>
          {operation === 'checking' ? 'Checking…' : operation === 'saving' ? 'Saving…' : saveLabel(!!connection, check)}
        </Button>
      </ModalFooter>
    </form>
  </Modal>;
}

function ConnectionFields({ input, platform, platforms, editing, duplicate, busy, update }: {
  input: ConnectionInput;
  platform: ConnectionPlatform | undefined;
  platforms: ConnectionPlatform[];
  editing: boolean;
  duplicate: boolean;
  busy: boolean;
  update: (patch: Partial<ConnectionInput>) => void;
}) {
  const pinned = editing || !!input.reservationId;
  const folder = pinned ? input.directory : platform?.existingDirectory;
  return <>
    {editing ? <label className={styles.field}>Platform
      <SelectField value={input.kind} disabled>
        <option value="" disabled>Choose a platform</option>
        {platforms.map(({ id, label }) => <option key={id} value={id}>{label}</option>)}
      </SelectField>
    </label> : <div className={styles.field}>
      <span>Platform</span>
      <SearchSelect
        ariaLabel="Platform"
        placeholder="Choose a platform"
        searchLabel="Search platforms"
        floating
        autoFocus={!input.kind}
        value={input.kind}
        disabled={busy}
        options={platforms.map(({ id, label }) => ({ value: id, label, icon: <PlatformLogo platform={id} /> }))}
        onChange={kind => {
          if (kind !== input.kind) update({ kind, configuration: 'existing', directory: '' });
        }}
      />
    </div>}
    <label className={styles.field}>Name
      <TextField data-autofocus={input.kind ? true : undefined} value={input.name} placeholder={platform ? `${platform.label} Work` : 'Work account'} maxLength={80} required disabled={busy}
        onChange={event => update({ name: event.target.value })} aria-invalid={duplicate || undefined} aria-describedby="connection-name-help" />
    </label>
    <span id="connection-name-help" className={styles.hint}>{duplicate ? 'A connection with this name already exists.' : 'Shown in the session picker. For example, Claude Personal or Codex Work.'}</span>
    <label className={styles.field}>Configuration
      <SelectField value={input.configuration} disabled={!platform || editing || busy} onChange={event => update({ configuration: event.target.value as ConnectionInput['configuration'], directory: '' })}>
        <option value="existing">{pinned && input.configuration === 'existing' ? 'Existing configuration' : 'Default configuration'}</option>
        {(platform?.supportsIsolation || input.configuration === 'isolated') && <option value="isolated">Create specific</option>}
        {(platform?.supportsSpecific || input.configuration === 'specific') && <option value="specific">Use specific</option>}
      </SelectField>
    </label>
    {input.configuration === 'existing' ? <>
      {folder && <div><strong>Configuration folder</strong><p className={styles.path}>{folder}</p></div>}
      {platform && <p className={styles.hint}>{pinned ? 'This setup keeps its original configuration folder.' : `Ocman uses the default ${platform.label} configuration on this machine.`} Credentials stay with the coding tool.</p>}
      {platform && !platform.supportsIsolation && platform.isolationNote && <p className={styles.note}>{platform.isolationNote}</p>}
    </> : input.configuration === 'specific' ? <>
      <label className={styles.field}>Configuration folder
        <TextField required value={input.directory} disabled={busy} aria-describedby="specific-folder-help"
          onChange={event => update({ directory: event.target.value })} />
      </label>
      <p className={styles.hint} id="specific-folder-help">Enter the full path to an existing {platform?.label} configuration folder on the selected machine.</p>
    </> : <p className={styles.note}>Ocman creates a new configuration folder for this connection. Sign in separately. {platform?.isolationNote}</p>}
    {editing && <>
      <p className={styles.hint}>To use a different configuration or account, add a new connection. Existing sessions stay on this one.</p>
      <label className={styles.checkbox}><CheckboxField checked={input.enabled} disabled={busy} onChange={event => update({ enabled: event.target.checked })} /> Available for new sessions</label>
    </>}
  </>;
}

function ConnectionCheckResult({ input, platform, check, editing }: { input: ConnectionInput; platform: ConnectionPlatform | undefined; check: ConnectionCheck; editing: boolean }) {
  const blocked = check.status === 'error' || check.status === 'sign-in-required' || check.status === 'dependencies-missing';
  const status = connectionStatusLabel[check.status];
  const checks = check.checks.filter(item => !item.detail || item.detail !== check.instructions);
  const configuration = input.configuration === 'isolated' ? 'Separate configuration' : input.configuration === 'specific' ? 'Specific configuration' : 'Existing configuration';
  return <>
    <div className={styles.summary}><strong>{input.name.trim()}</strong><span>{platform && platform.label !== input.name.trim() && `${platform.label} · `}{configuration}</span></div>
    {blocked ? <InlineAlert>
      <strong className={styles.failure}><i className="bi bi-exclamation-triangle-fill" aria-hidden="true" /> {status}</strong>
      {check.instructions && <span className={styles.reason}>{check.instructions}</span>}
    </InlineAlert> : <strong role="status">{status}</strong>}
    {check.account && <p className={styles.note}>Account: {check.account}</p>}
    {check.directory && <div><strong>Configuration folder</strong><p className={styles.path}>{check.directory}</p></div>}
    {checks.length > 0 && <ul className={styles.checks}>{checks.map((value, index) => <li key={index}><i className={`bi ${value.ok ? 'bi-check-circle' : 'bi-exclamation-circle'}`} aria-hidden="true" /><div><strong>{value.label}</strong><span>{value.detail}</span></div></li>)}</ul>}
    {!blocked && check.instructions && <p className={styles.note}>{check.instructions}</p>}
    {check.status !== 'ready' && check.command && <>
      {check.status === 'sign-in-required' && <p className={styles.note}>Run this command in a terminal on the connection’s machine. Finish signing in, then select <strong>Check again</strong>.</p>}
      <div className={styles.command}><code>{check.command}</code><CopyButton text={check.command} label="Copy sign-in command" /></div>
    </>}
    {check.status !== 'ready' && !editing && <p className={styles.hint}>Saving for later keeps your settings. You can start sessions once the connection is ready.</p>}
  </>;
}
