import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../lib/api';
import { shortPath } from '../lib/format';
import type { PullRequestRow } from '../lib/pullRequestsApi';
import { postHandle, PR_FIXES, UpstreamApiError, type HandleResponse, type PRFixAction } from '../lib/upstreamApi';
import { useMachinePlatformState } from '../lib/useCapabilities';
import { useNamedModelCatalog } from '../lib/useNamedModelCatalog';
import { projectRootForDirectory } from '../lib/worktrees';
import { Button, SelectField, TextareaField } from './Control';
import { InlineAlert } from './InlineAlert';
import { Modal } from './Modal';
import { ModalFooter } from './ModalFooter';
import { ModalHeader } from './ModalHeader';
import { ModelSelect } from './ModelSelect';
import styles from './LaunchPullRequestFixModal.module.css';

/** The connected projects of the row's sessions. A session's own worktree may be gone, its project is not. */
function launchProjects(row: PullRequestRow) {
  const projects = row.sessions.filter((session) => session.reachable).map(({ remoteId, remoteName, platform, directory }) => {
    const root = projectRootForDirectory(directory);
    return { key: `${remoteId}:${root}`, remoteId, platform, directory: root, label: `${shortPath(root)} · ${remoteId === 'local' ? 'This machine' : remoteName || remoteId}` };
  });
  return projects.filter((project, index) => projects.findIndex(({ key }) => key === project.key) === index);
}

/** Starts a session that works on one problem of a PR, on the PR's branch. */
export function LaunchPullRequestFixModal({ row, action, onClose, onLaunched }: {
  row: PullRequestRow; action: PRFixAction; onClose: () => void; onLaunched: (result: HandleResponse) => void;
}) {
  // Fixed when opened: a background refresh must not change the target.
  const [projects] = useState(() => launchProjects(row));
  const [projectKey, setProjectKey] = useState(projects[0]?.key ?? '');
  const [model, setModel] = useState('');
  const [reasoning, setReasoning] = useState('');
  const [intent, setIntent] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [fetchTarget, setFetchTarget] = useState<string | null>(null);
  const project = projects.find(({ key }) => key === projectKey);
  const directory = project?.directory ?? '', remoteId = project?.remoteId ?? 'local';

  // Wait for capabilities before choosing the legacy catalog.
  const machine = useMachinePlatformState(remoteId);
  const named = machine.platforms.some((platform) => !!platform.kind);
  const prepared = useQuery({
    queryKey: ['pull-request-fix-models', remoteId, directory, project?.platform], enabled: !!project && machine.ready && !named, retry: false, staleTime: 60_000,
    queryFn: ({ signal }) => api.prepareSession({ directory, remoteId, platform: project?.platform }, signal),
  });
  const catalog = useNamedModelCatalog(directory, remoteId, (prepared.data?.models.models ?? []).filter((entry) =>
    !entry.hidden && (!prepared.data?.models.hasProviders || entry.isAvailable !== false)));
  const modelsLoading = machine.pending || (named ? catalog.loading : prepared.isLoading);
  const modelsFailed = machine.error || (named ? catalog.error : prepared.isError);

  const title = PR_FIXES.find((fix) => fix.action === action)?.label ?? '';
  const name = `${row.remote.repo}#${row.number}`;
  const fail = (err: unknown) => {
    if (err instanceof UpstreamApiError && err.envelope?.error.code === 'requires_fetch') setFetchTarget(err.envelope.error.fetchTarget ?? '');
    else setError(err instanceof Error ? err.message : 'Could not start the session.');
    setBusy(false);
  };
  const launch = () => {
    if (busy || !project) return;
    setBusy(true);
    setError('');
    void postHandle({
      dir: directory, remoteId, repository: { host: row.remote.host, repo: row.remote.repo },
      type: 'pr', number: row.number, mode: 'worktree', action, fetchHead: fetchTarget !== null,
      // A chosen model selects its own platform.
      ...(model ? { model, reasoning } : { platform: project.platform }),
      ...(intent.trim() ? { intent: intent.trim() } : {}),
    }).then(onLaunched, fail);
  };

  return <Modal label={title} onClose={onClose} canClose={!busy}>
    <ModalHeader title={title} description={`${name} · ${row.pr.title}`} closeLabel={`Close ${title.toLowerCase()}`} onClose={onClose} canClose={!busy} />
    <form className={styles.form} onSubmit={(event) => { event.preventDefault(); launch(); }}>
      {projects.length > 1 && <label className={styles.field}>Project
        <SelectField aria-label="Project" value={projectKey} disabled={busy} onChange={(event) => {
          setProjectKey(event.target.value);
          // Models and fetched branches belong to the project's machine.
          setModel(''); setReasoning(''); setFetchTarget(null); setError('');
        }}>
          {projects.map(({ key, label }) => <option key={key} value={key}>{label}</option>)}
        </SelectField>
      </label>}
      <div className={styles.field}><span>Model</span>
        <ModelSelect floating value={model} models={[]} modelEntries={catalog.entries} disabled={busy || modelsLoading}
          onChange={(next) => { if (next !== model) setReasoning(''); setModel(next); }} reasoning={{ value: reasoning, onChange: setReasoning }} />
        {modelsLoading && <small role="status">Loading models…</small>}
        {modelsFailed && <small role="alert">Some models could not be loaded. You can still use the default model.</small>}
      </div>
      <label className={styles.field}>Additional instructions (optional)
        <TextareaField aria-label="Additional instructions" rows={3} value={intent} disabled={busy} onChange={(event) => setIntent(event.target.value)} />
      </label>
      <p className={styles.help}>Starts a new session in a worktree on <code>{row.pr.branch}</code>, or in the checkout that already has this branch.</p>
      {fetchTarget !== null && <InlineAlert tone="warning">This PR is from a fork. Fetch pull/{row.number}/head{fetchTarget && ` into ${fetchTarget}`} and create a worktree?</InlineAlert>}
      {error && <InlineAlert>{error}</InlineAlert>}
      <ModalFooter label={`${title} actions`}>
        <Button type="button" onClick={onClose} disabled={busy}>Cancel</Button>
        <Button type="submit" variant="accent" disabled={busy || !project} aria-busy={busy}>{busy ? 'Starting…' : fetchTarget !== null ? 'Fetch and start' : 'Start session'}</Button>
      </ModalFooter>
    </form>
  </Modal>;
}
