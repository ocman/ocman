import { useRef, useState, type CSSProperties } from 'react';
import type { ConnectionCheck, ConnectionInput, ConnectionPlatform, PlatformConnection } from '../lib/platformConnections';
import { connectionAvailabilityLabel, connectionStartingHint } from '../lib/platformConnections';
import { useConfirm } from '../lib/useConfirm';
import { Button, ButtonGroup } from './Control';
import { DataTableGroup, DataTableRow, DataTableRowButton } from './DataTable';
import { InlineAlert } from './InlineAlert';
import { LoadingState } from './LoadingState';
import { PageState } from './PageState';
import { PlatformConnectionDialog } from './PlatformConnectionDialog';
import { PlatformLogo } from './PlatformBadge';
import styles from './PlatformConnections.module.css';

export type PlatformConnectionsProps = {
  recoveredInput?: ConnectionInput;
  onAbandon?: () => Promise<void>;
  /** Null means initial loading, not an empty installation. */
  connections: PlatformConnection[] | null;
  platforms: ConnectionPlatform[];
  machineName: string;
  error?: string;
  readOnlyReason?: string;
  onboarding?: boolean;
  onRetry: () => void;
  onSave: (input: ConnectionInput, id?: string) => Promise<void>;
  onCheck: (input: ConnectionInput) => Promise<ConnectionCheck>;
  onRemove: (id: string) => Promise<void>;
  onDefault: (id: string) => Promise<void>;
  onEnabledChange: (id: string, enabled: boolean) => Promise<void>;
  onContinue?: () => void | Promise<void>;
  onTour?: () => Promise<void>;
};

function emptyDescription(platforms: ConnectionPlatform[]) {
  const reuse = 'Already signed in on this machine? Reuse that configuration, or create a separate one for another account.';
  if (platforms.length === 0) return reuse;
  return `Connect ${new Intl.ListFormat('en', { type: 'disjunction' }).format(platforms.map(value => value.label))}. ${reuse}`;
}

function shuffledIds(platforms: ConnectionPlatform[]) {
  const ids = platforms.map(platform => platform.id);
  for (let last = ids.length - 1; last > 0; last--) {
    const pick = Math.floor(Math.random() * (last + 1));
    [ids[last], ids[pick]] = [ids[pick], ids[last]];
  }
  return ids;
}

const MAX_COLUMNS = 5;

/** One row while it fits, then the fewest rows of near-equal length, so no choice is left alone. */
function choiceColumns(count: number) {
  return Math.ceil(count / Math.max(1, Math.ceil(count / MAX_COLUMNS)));
}

/** Random order, so no platform is favored. Fixed while mounted, so refetches do not move the choices. */
function FirstPlatformChoices({ platforms, disabled, onChoose }: { platforms: ConnectionPlatform[]; disabled: boolean; onChoose: (platform: ConnectionPlatform) => void }) {
  const [order] = useState(() => shuffledIds(platforms));
  const position = (platform: ConnectionPlatform) => {
    const index = order.indexOf(platform.id);
    return index < 0 ? order.length : index;
  };
  const choices = [...platforms].sort((a, b) => position(a) - position(b));
  return <div className={styles.platforms} style={{ '--columns': choiceColumns(choices.length) } as CSSProperties}>{choices.map(platform => <Button key={platform.id} variant="ghost" disabled={disabled} onClick={() => onChoose(platform)}>
    <PlatformLogo platform={platform.id} />{platform.label}
  </Button>)}</div>;
}

/** Shared by Settings and first-run onboarding; runtime and owner calls stay outside the view. */
export function PlatformConnections({ connections, platforms, machineName, error, readOnlyReason, onboarding = false, recoveredInput, onAbandon, onRetry, onSave, onCheck, onRemove, onDefault, onEnabledChange, onContinue, onTour }: PlatformConnectionsProps) {
  const [editor, setEditor] = useState<PlatformConnection | { platform?: ConnectionPlatform } | null>(null);
  const [pending, setPending] = useState<string | null>(null);
  const lock = useRef(false);
  const [actionError, setActionError] = useState('');
  const [notice, setNotice] = useState('');
  const confirm = useConfirm();
  const writable = !readOnlyReason && pending === null;

  async function mutate(id: string, action: () => void | Promise<void>, message = '') {
    if (lock.current) return;
    lock.current = true;
    setPending(id);
    setActionError('');
    setNotice('');
    try { await action(); setNotice(message); }
    catch (err) { setActionError(err instanceof Error ? err.message : 'Could not update platform connection. Try again.'); }
    finally { lock.current = false; setPending(null); }
  }

  async function remove(connection: PlatformConnection) {
    const accepted = await confirm({ title: `Remove ${connection.name}?`, description: 'This removes the connection from new-session choices. Session history and native credentials are kept. Active work must finish before the connection is detached.', confirmLabel: 'Remove connection', destructive: true });
    if (accepted) await mutate(connection.id, () => onRemove(connection.id), `${connection.name} removed.`);
  }

  if (connections === null) return error
    ? <PageState compact error title="Platform connections unavailable" description={error} onRetry={onRetry} />
    : <LoadingState>Loading platform connections…</LoadingState>;

  const readyDefault = connections.find(value => value.isDefault && value.enabled && value.status === 'ready');
  const firstSetup = onboarding && connections.length === 0;
  const editing = editor && 'kind' in editor ? editor : undefined;
  const selected = editor && 'platform' in editor ? editor.platform : undefined;
  const resume = !selected || recoveredInput?.kind === selected.id ? recoveredInput : undefined;
  return <section className={styles.root} aria-label="Platform connections">
    {!firstSetup && <div className={styles.toolbar}>
      <div><strong>Platform connections</strong><p className={styles.hint}>{machineName} · Keep work and personal accounts separate.</p></div>
      {connections.length > 0 && <Button variant="accent" disabled={!writable || platforms.length === 0} onClick={() => setEditor({})}>Add connection</Button>}
    </div>}
    {recoveredInput && !editor && <InlineAlert tone="warning">Unfinished connection setup <Button onClick={() => setEditor({})}>Resume setup</Button></InlineAlert>}
    {readOnlyReason && <InlineAlert>{readOnlyReason}</InlineAlert>}
    {error && <InlineAlert>{error} <Button onClick={onRetry} size="small">Retry</Button></InlineAlert>}
    {firstSetup ? <div className={styles.guide}>
      <span className={styles.progress}>{machineName}</span>
      <h1>Add your first connection</h1>
      <p>Connect a coding tool you use on this machine. Ocman checks your sign-in before you save the connection.</p>
      <FirstPlatformChoices platforms={platforms} disabled={!writable} onChoose={platform => setEditor({ platform })} />
      <Button variant="accent" size="large" disabled={!writable || platforms.length === 0} onClick={() => setEditor({})}>Add connection <i className="bi bi-arrow-right" aria-hidden="true" /></Button>
    </div> : connections.length === 0 ? <PageState compact icon="bi-plug" title="No platform connections"
      description={emptyDescription(platforms)}>
      <Button variant="accent" disabled={!writable || platforms.length === 0} onClick={() => setEditor({})}>Add connection</Button>
    </PageState> : <DataTableGroup label={machineName} noun="connections" count={connections.length}>
      {connections.map(connection => <DataTableRow key={connection.id}
        primary={<div className={styles.name}><PlatformLogo platform={connection.kind} /><DataTableRowButton disabled={!writable} onClick={() => setEditor(connection)}>{connection.name}</DataTableRowButton>{connection.isDefault && <span className={styles.badge}>{connection.enabled ? 'Default' : 'Default (disabled)'}</span>}</div>}
        secondary={<div className={styles.details}><span>{platforms.find(value => value.id === connection.kind)?.label ?? connection.kind}</span><span>{connection.account ?? 'Account not verified'}</span><span className={styles.path} title={connection.directory}>{connection.configuration === 'isolated' ? 'Separate configuration' : 'Existing configuration'}{connection.directory ? ` · ${connection.directory}` : ''}</span></div>}
        meta={<div className={styles.rowMeta}>
          <span aria-live="polite" className={styles.status} data-ready={connection.enabled && connection.status === 'ready' ? '' : undefined}>{connectionAvailabilityLabel(connection)}</span>
          <ButtonGroup label={`${connection.name} actions`}>
            {!connection.isDefault && <Button size="small" disabled={!writable || !connection.enabled || connection.status !== 'ready'} onClick={() => { void mutate(connection.id, () => onDefault(connection.id), `${connection.name} is now the default.`); }}>Set default</Button>}
            <Button size="small" disabled={!writable} onClick={() => setEditor(connection)} aria-label={`Edit ${connection.name}`}>Edit</Button>
            <Button size="small" disabled={!writable} aria-label={`${connection.enabled ? 'Disable' : 'Enable'} ${connection.name}`}
              onClick={() => { void mutate(connection.id, () => onEnabledChange(connection.id, !connection.enabled), `${connection.name} ${connection.enabled ? 'disabled' : 'enabled'}.`); }}>{connection.enabled ? 'Disable' : 'Enable'}</Button>
            <Button size="small" variant="danger" disabled={!writable} onClick={() => { void remove(connection); }} aria-label={`Remove ${connection.name}`}>Remove</Button>
          </ButtonGroup>
        </div>} />)}
    </DataTableGroup>}
    {connections.some(row => row.enabled && row.status === 'starting') && <p className={styles.hint}>{connectionStartingHint}</p>}
    {connections.length > 0 && <p className={styles.hint}>Choose a named connection when starting a session. Disabling a connection prevents new sessions without removing its history or credentials. Existing sessions keep their original connection; Ocman never switches accounts automatically.</p>}
    {actionError && <InlineAlert>{actionError}</InlineAlert>}
    {notice && <p role="status">{notice}</p>}
    {onboarding && !firstSetup && <div className={styles.onboardingActions}>
      <span className={styles.hint}>{readyDefault ? `${readyDefault.name} is ready.` : 'Set a ready connection as the default to continue.'}</span>
      <ButtonGroup label="Onboarding actions">
        {onTour && readyDefault && <Button disabled={!writable} onClick={() => { void mutate('tour', onTour); }}>{pending === 'tour' ? 'Saving…' : 'Take a quick tour'}</Button>}
        {onContinue && <Button variant="accent" disabled={!writable || !readyDefault} onClick={() => { void mutate('continue', onContinue); }}>{pending === 'continue' ? 'Saving…' : 'Choose a project'}</Button>}
      </ButtonGroup>
    </div>}
    {editor && <PlatformConnectionDialog platforms={platforms} connections={connections} connection={editing} initialPlatform={selected} recoveredInput={resume} onAbandon={!editing && resume ? onAbandon : undefined} onCheck={onCheck} onSave={onSave} onClose={() => setEditor(null)} />}
  </section>;
}
