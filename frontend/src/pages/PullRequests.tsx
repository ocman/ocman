import { useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Button, SearchField, SelectField } from '../components/Control';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../components/DropdownMenu';
import { HostBadge } from '../components/HostBadge';
import { IconButton } from '../components/IconButton';
import { InlineAlert } from '../components/InlineAlert';
import { LaunchPullRequestFixModal } from '../components/LaunchPullRequestFixModal';
import { ModalReturnFocusContext } from '../components/ModalReturnFocusContext';
import { PageState } from '../components/PageState';
import { PullRequestChecks } from '../components/PullRequestChecks';
import { PullRequestSessions } from '../components/PullRequestSessions';
import { RefreshButton } from '../components/RefreshButton';
import { RelativeTimestamp } from '../components/RelativeTime';
import { SkeletonLines } from '../components/Skeleton';
import { usePageTitle } from '../lib/headerContext';
import { beginLinkedPRRead, useConfirmedPRMerges } from '../lib/linkedPRState';
import { prWorkflowApi } from '../lib/prWorkflowApi';
import { NEXT_STEPS, pullRequestKey, pullRequestLink, pullRequestStatus, pullRequestsApi, repositoryKey, type PullRequestRow, type PullRequestSession, type PullRequestsResponse } from '../lib/pullRequestsApi';
import { queryEventRefresh } from '../lib/queryEventRefresh';
import { pollingQuery } from '../lib/resilientPolling';
import { PR_FIXES, type HandleResponse, type PRFixAction } from '../lib/upstreamApi';
import { useLocalAccess } from '../lib/useCapabilities';
import { useConfirm } from '../lib/useConfirm';
import { onPRMetadataUpdated } from '../lib/useGlobalEvents';
import styles from './PullRequests.module.css';

const QUERY_KEY = ['pull-requests'];
const NO_ROWS: PullRequestRow[] = [];
const TONE_ICON = { bad: 'bi-x-circle', good: 'bi-check-circle', busy: 'bi-circle-half', quiet: 'bi-dash-circle' } as const;

/** Options by stable identity. A label shared by several of them gets its detail. */
function filterOptions(entries: { value: string; label: string; detail: string }[], selected: string) {
  const options = [...new Map(entries.map((entry) => [entry.value, entry])).values()];
  if (selected && !options.some(({ value }) => value === selected)) options.push({ value: selected, label: selected, detail: '' });
  return options.map(({ value, label, detail }) => ({ value, label: options.filter((other) => other.label === label).length > 1 ? `${label} (${detail})` : label }))
    .sort((a, b) => a.label.localeCompare(b.label));
}

/** Filters live in the URL, so a filtered list can be shared and restored. */
function usePullRequestFilters(open: PullRequestRow[]) {
  const [params, setParams] = useSearchParams();
  const search = params.get('q') ?? '', repo = params.get('repo') ?? '', machine = params.get('machine') ?? '';
  const filter = (key: string, value: string, replace = false) => setParams((previous) => {
    const next = new URLSearchParams(previous);
    if (value) next.set(key, value); else next.delete(key);
    return next;
  }, { replace });
  const clear = () => setParams((previous) => {
    const next = new URLSearchParams(previous);
    for (const key of ['q', 'repo', 'machine']) next.delete(key);
    return next;
  });
  const needle = search.trim().toLowerCase();
  const rows = open.filter((row) => (!repo || repositoryKey(row) === repo)
    && (!machine || row.sessions.some((session) => session.remoteId === machine))
    && (!needle || [row.pr.title, `${row.remote.repo}#${row.number}`, row.pr.branch, ...row.sessions.map((session) => session.title)]
      .some((text) => text.toLowerCase().includes(needle))));
  const repos = filterOptions(open.map((row) => ({ value: repositoryKey(row), label: row.remote.repo, detail: row.remote.host })), repo);
  const machines = filterOptions(open.flatMap((row) => row.sessions.map(({ remoteId, remoteName }) => (
    { value: remoteId, label: remoteId === 'local' ? 'This machine' : remoteName || remoteId, detail: remoteId }))), machine);
  return {
    rows, clear, active: !!(needle || repo || machine),
    controls: <>
      <SearchField className={styles.search} aria-label="Search pull requests" placeholder="Search PRs and sessions" value={search} onChange={(event) => filter('q', event.target.value, true)} />
      <div className={styles.selects}>
        <SelectField aria-label="Repository" value={repo} onChange={(event) => filter('repo', event.target.value)}>
          <option value="">All repositories</option>{repos.map(({ value, label }) => <option key={value} value={value}>{label}</option>)}
        </SelectField>
        {(machines.length > 1 || machine) && <SelectField aria-label="Machine" value={machine} onChange={(event) => filter('machine', event.target.value)}>
          <option value="">All machines</option>{machines.map(({ value, label }) => <option key={value} value={value}>{label}</option>)}
        </SelectField>}
      </div>
    </>,
  };
}

export function PullRequests() {
  usePageTitle('Pull requests');
  const client = useQueryClient();
  const confirm = useConfirm();
  const [merging, setMerging] = useState('');
  const [unlinking, setUnlinking] = useState<ReadonlySet<string>>(new Set());
  const [actionError, setActionError] = useState('');
  // Kept here, not in the row, so a refresh that moves the PR leaves the dialog open.
  const [fix, setFix] = useState<{ row: PullRequestRow; action: PRFixAction }>();
  const fixTrigger = useRef<HTMLElement>(null);
  const [launched, setLaunched] = useState<{ name: string; session: HandleResponse }>();
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState('');
  const localAccess = useLocalAccess();
  const list = useQuery({ queryKey: QUERY_KEY, enabled: localAccess, ...pollingQuery((signal) => pullRequestsApi.list(signal), 60_000) });
  useEffect(() => onPRMetadataUpdated(queryEventRefresh(client, QUERY_KEY).schedule), [client]);

  const saved = list.data?.pullRequests ?? NO_ROWS;
  // A merge confirmed in any other view is final here too.
  const merged = useConfirmedPRMerges(saved.map((row) => pullRequestLink(row, row.sessions[0])));
  const open = saved.filter((_, index) => !merged[index]);

  const unavailable = list.data?.unavailableMachines ?? [];
  const { rows, active, clear, controls } = usePullRequestFilters(open);

  const refresh = async () => {
    setRefreshing(true);
    try {
      await pullRequestsApi.list(undefined, true);
      setRefreshError('');
      // Only starts the reads: its rows can be older than what an event fetched since.
      await client.invalidateQueries({ queryKey: QUERY_KEY });
    } catch (error) {
      setRefreshError(error instanceof Error ? error.message : 'Try again.');
    }
    setRefreshing(false);
  };
  const merge = async (row: PullRequestRow, { sessionId, platform }: PullRequestSession) => {
    if (!await confirm({ title: `Merge PR #${row.number}?`, description: `Merge "${row.pr.title}" using the forge's default merge method. Current checks will be verified again before merging.`, confirmLabel: 'Merge PR' })) return;
    setMerging(pullRequestKey(row));
    setActionError('');
    try {
      const result = await prWorkflowApi.change(sessionId, platform, { action: 'merge', number: row.number, host: row.remote.host, repo: row.remote.repo, headSha: row.pr.headSha });
      if (result) beginLinkedPRRead(client)([result]);
    } catch (error) {
      setActionError(`Could not merge ${row.remote.repo}#${row.number}. ${error instanceof Error ? error.message : ''}`.trim());
    }
    setMerging('');
    void client.invalidateQueries({ queryKey: QUERY_KEY });
  };
  const unlink = async (row: PullRequestRow) => {
    const key = pullRequestKey(row), name = `${row.remote.repo}#${row.number}`;
    const from = row.sessions.length === 1 ? 'its session' : `all ${row.sessions.length} sessions`;
    if (!await confirm({
      title: `Unlink PR #${row.number}?`, confirmLabel: 'Unlink PR', destructive: true,
      description: `Unlink "${row.pr.title}" from ${from} and stop watching it. It disappears from this list. The PR, its branch and the sessions are kept.${
        unavailable.length > 0 ? ` Sessions on ${unavailable.join(', ')} may stay linked, because their links cannot be read now.` : ''}`,
    })) return;
    setUnlinking((current) => new Set(current).add(key));
    setActionError('');
    try {
      const { failedMachines } = await pullRequestsApi.unlink(row);
      if (failedMachines.length > 0) {
        setActionError(`${name} may still be linked on ${failedMachines.join(', ')}. Check that ocman is connected and up to date there, then unlink it again.`);
        void client.invalidateQueries({ queryKey: QUERY_KEY });
      } else {
        // A read that started before the unlink can still contain the PR.
        await client.cancelQueries({ queryKey: QUERY_KEY });
        client.setQueryData<PullRequestsResponse>(QUERY_KEY, (data) => data && { ...data, pullRequests: data.pullRequests.filter((other) => pullRequestKey(other) !== key) });
      }
    } catch (error) {
      setActionError(`Could not unlink ${name}. ${error instanceof Error ? error.message : ''}`.trim());
    }
    setUnlinking((current) => { const next = new Set(current); next.delete(key); return next; });
  };

  if (!localAccess) return <main className={styles.page}>
    <PageState icon="bi-lock" title="Pull requests need local access" description="Open ocman on the machine it runs on, or through its configured public address, to see linked pull requests." />
  </main>;
  if (list.isError && !list.data) return <main className={styles.page}>
    <PageState error title="Pull requests are unavailable" description={list.error.message} onRetry={() => void list.refetch()} retrying={list.isFetching} />
  </main>;
  const repoCount = new Set(rows.map(repositoryKey)).size;
  const steps = NEXT_STEPS.map((step) => ({ ...step, rows: rows.filter((row) => row.nextStep === step.id) })).filter((step) => step.rows.length > 0);

  return <main className={styles.page}>
    <header className={styles.header}>
      <p className={styles.count} role="status">{list.data ? `${rows.length} open across ${repoCount} ${repoCount === 1 ? 'repository' : 'repositories'}` : 'Pull requests linked to your sessions.'}</p>
      <div className={styles.filters}>
        {controls}
        <RefreshButton label="Refresh pull requests" loading={refreshing || !!list.data?.refreshing} onClick={() => void refresh()} />
      </div>
    </header>
    {refreshError ? <InlineAlert onRetry={() => void refresh()} retrying={refreshing}>Could not refresh pull requests. {refreshError}</InlineAlert>
      : list.error && <InlineAlert onRetry={() => void list.refetch()} retrying={list.isFetching}>Could not refresh pull requests. {list.error.message}</InlineAlert>}
    {actionError && <InlineAlert>{actionError}</InlineAlert>}
    {launched && <LaunchNotice {...launched} />}
    {unavailable.length > 0 && <InlineAlert tone="warning">Pull requests from {unavailable.join(', ')} may be missing. The {unavailable.length === 1 ? 'machine is' : 'machines are'} offline, still syncing or running an older version.</InlineAlert>}
    {list.isPending ? <SkeletonLines rows={8} label="Loading pull requests" />
      : steps.length > 0 ? <div className={styles.queue}>{steps.map((step) => <section key={step.id} aria-label={step.label}>
        <h2 className={styles.step}><i className={`bi ${step.icon}`} aria-hidden="true" />{step.label}<span className={styles.stepCount}>{step.rows.length}</span><small>{step.hint}</small></h2>
        <ul>{step.rows.map((row) => <Row key={pullRequestKey(row)} row={row} refreshing={!!list.data?.refreshing} merging={merging}
          unlinking={unlinking.has(pullRequestKey(row))} onUnlink={() => void unlink(row)}
          onFix={step.id === 'needs' ? (action, trigger) => { fixTrigger.current = trigger; setFix({ row, action }); } : undefined}
          onMerge={step.id === 'ready' && row.pr.headSha ? (session) => void merge(row, session) : undefined} />)}</ul>
      </section>)}</div>
      : active ? <PageState icon="bi-search" title="No matching pull requests" description="Try a different search or clear your filters to see all open pull requests."><Button type="button" onClick={clear}>Clear filters</Button></PageState>
      : <PageState icon="bi-git" title="No open pull requests" description="Open pull requests linked to your sessions appear here. Link one from a session's PRs & Issues pane, or ask your agent to link it." />}
    {fix && <ModalReturnFocusContext value={fixTrigger}>
      <LaunchPullRequestFixModal row={fix.row} action={fix.action} onClose={() => setFix(undefined)} onLaunched={(session) => {
        setFix(undefined);
        setLaunched({ name: `${fix.row.remote.repo}#${fix.row.number}`, session });
        void client.invalidateQueries({ queryKey: QUERY_KEY });
      }} />
    </ModalReturnFocusContext>}
  </main>;
}

function LaunchNotice({ name, session }: { name: string; session: HandleResponse }) {
  const link = <Link to={`/session/${encodeURIComponent(session.childSessionId)}?platform=${encodeURIComponent(session.platform)}`}>Open session</Link>;
  return session.promptError
    ? <InlineAlert tone="warning">A session for {name} was created, but its first prompt was not sent. {link}</InlineAlert>
    : <p className={styles.launched} role="status">Started a session for {name}. {link}</p>;
}

/** Only problems the PR is known to have can be fixed; review comments are not read here. */
function FixMenu({ row, name, onFix }: { row: PullRequestRow; name: string; onFix: (action: PRFixAction, trigger: HTMLElement | null) => void }) {
  const trigger = useRef<HTMLButtonElement>(null);
  const applies = { feedback: true, checks: row.checks?.state === 'failure', conflicts: row.pr.mergeable === false };
  return <DropdownMenu>
    <DropdownMenuTrigger asChild>
      <Button ref={trigger} size="small" aria-label={`Actions for ${name}`}>Actions <i className="bi bi-chevron-down" aria-hidden="true" /></Button>
    </DropdownMenuTrigger>
    <DropdownMenuContent>
      {PR_FIXES.map(({ action, label }) => <DropdownMenuItem key={action} disabled={!applies[action]} onSelect={() => onFix(action, trigger.current)}>{label}…</DropdownMenuItem>)}
    </DropdownMenuContent>
  </DropdownMenu>;
}

function Row({ row, refreshing, merging, unlinking, onUnlink, onFix, onMerge }: {
  row: PullRequestRow; refreshing: boolean; merging: string; unlinking: boolean; onUnlink: () => void;
  onFix?: (action: PRFixAction, trigger: HTMLElement | null) => void; onMerge?: (session: PullRequestSession) => void;
}) {
  const status = pullRequestStatus(row, refreshing);
  const name = `${row.remote.repo}#${row.number}`;
  // The session's machine performs the merge or runs the fix, so it has to be connected.
  const reachable = row.sessions.find((session) => session.reachable);
  const machines = [...new Map(row.sessions.map((session) => [session.remoteId, session])).values()];
  return <li className={styles.row}>
    <div className={styles.main}>
      <a className={styles.title} href={/^https?:\/\//i.test(row.pr.url) ? row.pr.url : undefined} target="_blank" rel="noopener noreferrer">{row.pr.title}<i className="bi bi-box-arrow-up-right" aria-hidden="true" /></a>
      <div className={styles.meta}>
        <span title={`${row.remote.host}/${name}`}>{name}</span>
        {machines.map((session) => <HostBadge key={session.remoteId} remoteId={session.remoteId} remoteName={session.remoteName} />)}
        <RelativeTimestamp value={row.pr.updatedAt} />
        {row.sessions.some((session) => session.watching) && <span><i className="bi bi-eye" aria-hidden="true" /> Watching</span>}
      </div>
    </div>
    <div className={styles.status} data-tone={status.tone}><i className={`bi ${TONE_ICON[status.tone]}`} aria-hidden="true" /><PullRequestChecks link={pullRequestLink(row, reachable ?? row.sessions[0])} summary={row.checks} status={[status.label, status.detail].filter(Boolean).join(', ')} label={name}><span>{status.label}{status.detail && <small> · {status.detail}</small>}</span></PullRequestChecks></div>
    <div className={styles.sessions}><PullRequestSessions sessions={row.sessions} label={name} /></div>
    <div className={styles.actions}>
      {onFix && reachable && <FixMenu row={row} name={name} onFix={onFix} />}
      {onMerge && reachable && <Button size="small" variant="accent" aria-label={`Merge ${name}`} disabled={!!merging || unlinking} aria-busy={merging === pullRequestKey(row)} onClick={() => onMerge(reachable)}>Merge</Button>}
      <IconButton variant="ghost" icon="bi-x-lg" label={`Unlink ${name}`} disabled={unlinking || merging === pullRequestKey(row)} onClick={onUnlink} />
    </div>
  </li>;
}
