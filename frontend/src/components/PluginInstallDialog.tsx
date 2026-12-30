import { useState, type FormEvent } from 'react';
import { createPortal } from 'react-dom';
import { APIError } from '../lib/api.requests';
import { pluginInstall, type PluginInstallPlan, type PluginInstallStatus } from '../lib/pluginInstall';
import type { FollowedPluginInstall } from '../lib/usePluginInstall';
import { InlineAlert } from './InlineAlert';
import { Button, TextField } from './Control';
import { Modal } from './Modal';
import { ModalFooter } from './ModalFooter';
import { ModalHeader } from './ModalHeader';
import styles from './PluginInstallDialog.module.css';

function requestError(failure: unknown) {
  const status = failure instanceof APIError ? failure.status : 0;
  if (status === 409) return 'Another plugin installation is running on this host. Wait for it to finish.';
  if (status === 400) return 'This host rejected the request. It may need a newer ocman version.';
  if (status === 403) return 'Plugins can only be installed from a browser on the machine running ocman.';
  return 'Could not reach this host. Check its connection and retry.';
}

async function readPlan(owner: string, source: string): Promise<{ plan?: PluginInstallPlan; error?: string }> {
  try {
    const preview = await pluginInstall.preview(owner, source);
    return preview.plan ? preview : { error: preview.error || 'Could not read this repository.' };
  } catch (failure) {
    return { error: requestError(failure) };
  }
}

async function startPlan(owner: string, plan: PluginInstallPlan): Promise<{ status?: PluginInstallStatus; error?: string }> {
  try {
    return { status: await pluginInstall.start(owner, plan.source, plan.review) };
  } catch (failure) {
    return { error: requestError(failure) };
  }
}

function PlanReview({ plan, ownerName, updating }: { plan: PluginInstallPlan; ownerName: string; updating: boolean }) {
  const { manifest } = plan;
  const command = manifest.build?.command.join(' ');
  return <>
    <p><strong>{manifest.name}</strong>: {manifest.description}</p>
    <dl className={styles.facts}>
      <dt>{plan.method === 'checkout' ? 'Checkout' : 'Repository'}</dt><dd>{plan.source}</dd>
      <dt>Version</dt><dd>{!plan.commit.startsWith(plan.version) && `${plan.version}, `}commit <code>{plan.commit.slice(0, 12)}</code></dd>
      <dt>Plugin ID</dt><dd><code>{manifest.id}</code></dd>
      <dt>Grants it may request</dt><dd>{manifest.grants?.length ? manifest.grants.join(', ') : 'None'}</dd>
      {plan.checksum && <><dt>SHA-256</dt><dd><code>{plan.checksum}</code></dd></>}
    </dl>
    {plan.method === 'release' ? <p>Ocman downloads the executable from this GitHub release and verifies its checksum.</p>
      : <div role="note" className={styles.notice}>
        {plan.method === 'checkout'
          ? <p><strong>This plugin will be built in your checkout,</strong> including uncommitted changes.</p>
          : <p><strong>This plugin will be built from source.</strong> {plan.fallback}</p>}
        <p>Building runs <code>{command}</code> {plan.method === 'checkout' ? 'in that directory' : 'from the repository'} on {ownerName}.</p>
      </div>}
    {!!plan.missingTools?.length && <p role="alert" className={styles.error}>Install these tools on {ownerName} first, then check again: {plan.missingTools.join(', ')}.</p>}
    <p>Plugins are not sandboxed. {updating ? 'Updating' : 'Installing'} runs this publisher&apos;s code on {ownerName} with your user account, so only continue if you trust it.</p>
    <p>{updating
      ? 'An enabled plugin restarts with its current grants, including its interface if it has one. It stays disabled until you review it if the new version requests more. If it does not start, the previous version is restored.'
      : 'The plugin stays disabled until you approve its grants.'}</p>
  </>;
}

const LOST_RESULT = 'This host no longer has the result of the installation. Check the plugin list.';

function InstallProgress({ status }: { status: PluginInstallStatus }) {
  return <>
    {status.status === 'running' && <p role="status">{status.phase || 'Installing'}… You can close this window; the installation continues.</p>}
    {status.status === 'done' && <p role="status">{status.needsReview
      ? 'Installed. Review its grants and settings to enable it.'
      : 'Updated and running with its existing grants.'}</p>}
    {status.status === 'failed' && <p role="alert" className={styles.error}>{status.error}</p>}
    {status.status === 'idle' && <p role="status">{LOST_RESULT}</p>}
    {status.log && <pre className={styles.log} aria-label="Build output" tabIndex={0}>{status.log}</pre>}
  </>;
}

/** Reports a followed installation while its dialog is closed. */
export function PluginInstallNotice({ install, onOpen, onAcknowledge }: { install: FollowedPluginInstall; onOpen: () => void; onAcknowledge: () => void }) {
  const { status } = install;
  if (install.failedRead) return <InlineAlert onRetry={install.retry}>Could not read the plugin installation progress. It may still be running.</InlineAlert>;
  if (!status) return null;
  if (status.status === 'failed') return <InlineAlert onRetry={onOpen} retryLabel="Show details">Plugin installation failed. {status.error}</InlineAlert>;
  if (status.status === 'running') return <InlineAlert tone="warning" onRetry={onOpen} retryLabel="Show progress">Installing a plugin from {status.source}: {status.phase || 'Installing'}…</InlineAlert>;
  if (status.status === 'idle') return <InlineAlert tone="warning" onRetry={onAcknowledge} retryLabel="Dismiss">{LOST_RESULT}</InlineAlert>;
  return <InlineAlert tone="warning" onRetry={onAcknowledge} retryLabel={status.needsReview ? 'Review plugin' : 'Dismiss'}>
    {status.pluginId} was installed{status.needsReview ? '. Review its grants and settings to enable it.' : ' and is running with its existing grants.'}
  </InlineAlert>;
}

/**
 * Installs or updates a plugin from its repository. Nothing from the repository
 * runs before the review step is confirmed.
 */
export function PluginInstallDialog({ owner, ownerName, initialSource = '', installedIds, install: followed, onClose }: {
  owner: string; ownerName: string; initialSource?: string; installedIds: string[];
  install: FollowedPluginInstall; onClose: () => void;
}) {
  const [source, setSource] = useState(initialSource);
  const [plan, setPlan] = useState<PluginInstallPlan | null>(null);
  const [checking, setChecking] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState('');
  const following = !!followed.attempt;
  const progress = followed.status;
  const updating = !!plan && installedIds.includes(plan.manifest.id);
  const action = updating ? 'Update' : 'Install';

  async function check(event?: FormEvent) {
    event?.preventDefault();
    if (checking || !source.trim()) return;
    setChecking(true);
    setError('');
    const result = await readPlan(owner, source.trim());
    setPlan(result.plan ?? null);
    setError(result.error ?? '');
    setChecking(false);
  }

  async function install() {
    if (!plan) return;
    setStarting(true);
    setError('');
    const result = await startPlan(owner, plan);
    if (result.status) followed.follow(result.status);
    setError(result.error ?? '');
    setStarting(false);
  }

  function restart() {
    followed.acknowledge();
    setPlan(null);
    setError('');
  }

  const done = progress?.status === 'done';
  const title = initialSource || updating ? 'Update plugin' : 'Install plugin';
  return createPortal(<Modal label={title} onClose={onClose} canClose={!starting}>
    <ModalHeader title={title} description={`Host: ${ownerName}`} onClose={onClose} canClose={!starting} closeLabel="Close plugin installation" />
    <div className={styles.body}>
      {following ? progress ? <InstallProgress status={progress} /> : <p role="status">Reading the installation progress…</p>
        : plan ? <PlanReview plan={plan} ownerName={ownerName} updating={updating} />
          : <form id="plugin-install-source" className={styles.source} onSubmit={(event) => void check(event)}>
            <label htmlFor="plugin-source">Plugin repository</label>
            <TextField id="plugin-source" data-autofocus="" value={source} disabled={checking} placeholder="owner/name, https://… or ~/path/to/checkout"
              autoComplete="off" spellCheck={false} onChange={(event) => setSource(event.target.value)} />
            <p>Uses the latest GitHub release, or builds the plugin from source when there is no usable release. A path on {ownerName} is built in place and can be rebuilt later.</p>
          </form>}
      {checking && <p role="status">Checking the repository…</p>}
      {error && <p role="alert" className={styles.error}>{error}</p>}
      {!following && followed.lookupFailed && <InlineAlert onRetry={() => void followed.rejoin()}>Could not check for a running installation on this host.</InlineAlert>}
      {followed.failedRead && <p role="alert" className={styles.error}>Could not read the installation progress. It may still be running.</p>}
    </div>
    <ModalFooter label="Plugin installation actions">
      {following ? <>
        {progress?.status === 'failed' && <Button type="button" onClick={restart}>Start again</Button>}
        <Button type="button" variant={done ? 'accent' : undefined} onClick={onClose}>{done && progress.needsReview ? 'Review plugin' : done ? 'Done' : 'Close'}</Button>
      </> : <>
        {plan ? <Button type="button" disabled={starting} onClick={restart}>Back</Button> : <Button type="button" onClick={onClose}>Cancel</Button>}
        {plan ? <Button type="button" variant="accent" disabled={starting || !!plan.missingTools?.length} onClick={() => void install()}>
          {plan.method !== 'release' ? `Build and ${action.toLowerCase()}` : action}</Button>
          : <Button type="submit" form="plugin-install-source" variant="accent" disabled={checking || !source.trim()}>Check repository</Button>}
      </>}
    </ModalFooter>
  </Modal>, document.body);
}
