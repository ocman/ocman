import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { beginLinkedPRRead, useLinkedPRState, useLinkedPRVerification } from '../../lib/linkedPRState';
import { Button, ButtonGroup, TextareaField } from '../Control';
import { Modal } from '../Modal';
import { ModalHeader } from '../ModalHeader';
import { ModalFooter } from '../ModalFooter';
import { CopyButton } from '../CopyButton';
import { IconButton } from '../IconButton';
import { PRStatusBadge } from '../PRStatusBadge';
import { Tooltip } from '../Tooltip';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../DropdownMenu';
import { prSnapshotMessage, prWorkflowApi, type PRLink, type PRSidebarResponse } from '../../lib/prWorkflowApi';
import { useConfirm } from '../../lib/useConfirm';
import { useSessionLiveRefresh } from '../../lib/useSessionLiveRefresh';
import { onPRMetadataUpdated } from '../../lib/useGlobalEvents';
import { LinkedPRStatus } from './LinkedPRStatus';
import './SessionPullRequests.css';

interface Props {
  sessionId: string;
  platform: string;
  linksVersion?: number;
  refreshVersion?: number;
  onLinksLoaded?: (links: PRLink[]) => void;
  visible?: boolean;
  renderPanel?: (content: ReactNode) => ReactNode;
}
const linkKey = (link: PRLink) => `${link.remote.host}/${link.remote.repo}/${link.number}`;

export function SessionPullRequests(props: Props) {
  return <SessionLinks key={`${props.platform}:${props.sessionId}`} {...props} />;
}

function SessionLinks({ sessionId, platform, linksVersion, refreshVersion = 0, onLinksLoaded, visible = true, renderPanel = (content) => content }: Props) {
  const client = useQueryClient();
  const [savedLinks, setLinks] = useState<PRLink[] | null>(null);
  const shared = useLinkedPRState(savedLinks ?? []);
  const verification = useLinkedPRVerification((savedLinks ?? []).map((link, index) => shared[index] ?? link));
  const [outcomes, setOutcomes] = useState(new Map<string, Pick<PRLink, 'lastError'>>());
  const recordResults = (metadata: PRLink[]) => setOutcomes(new Map(metadata.map(link => [linkKey(link), { lastError: link.lastError }])));
  const [snapshotStatus, setSnapshotStatus] = useState<PRSidebarResponse['snapshotStatus']>();
  const [busyLinks, setBusyLinks] = useState<ReadonlySet<string>>(new Set());
  const [preparing, setPreparing] = useState(false);
  const [error, setError] = useState('');
  // Kept apart from load errors: a reload after one PR's action must not hide
  // another PR's failure.
  const [actionErrors, setActionErrors] = useState<ReadonlyMap<string, string>>(new Map());
  const [prompt, setPrompt] = useState<string | null>(null);
  const mounted = useRef(true);
  const loadVersion = useRef(0);
  const lastSaved = useRef<PRLink[] | null>(null);
  const openingMetadata = useRef<PRLink[] | null>(null);
  const refreshVersionRef = useRef(0);
  const lastRefresh = useRef(refreshVersion);
  const explicit = useRef<{ done: Promise<void>; invalidated: boolean } | null>(null);
  const confirm = useConfirm();
  const readSaved = useCallback((enrich = true, clearError = true) => {
    const version = ++loadVersion.current;
    const current = () => mounted.current && version === loadVersion.current;
    const publishSaved = beginLinkedPRRead(client);
    return prWorkflowApi.links(sessionId, platform, false).then(({ pullRequests, snapshotStatus }) => {
      if (!current()) return;
      if (clearError && (!enrich || !explicit.current)) setError('');
      setSnapshotStatus(snapshotStatus);
      if (snapshotStatus) {
        publishSaved(lastSaved.current ?? [], true);
        return;
      }
      const previous = lastSaved.current;
      const opening = openingMetadata.current;
      if (JSON.stringify(pullRequests) !== JSON.stringify(previous)) {
        setLinks(pullRequests);
        onLinksLoaded?.(pullRequests);
      }
      lastSaved.current = pullRequests;
      openingMetadata.current = null;
      if (enrich && !opening && !explicit.current && pullRequests.length > 0) {
        const refreshAtStart = refreshVersionRef.current;
        const publish = beginLinkedPRRead(client);
        void prWorkflowApi.metadata(sessionId, platform).then((result) => {
          if (!current() || refreshVersionRef.current !== refreshAtStart) return;
          if (result.snapshotStatus) {
            publish(pullRequests, true);
            setSnapshotStatus(result.snapshotStatus);
            return;
          }
          publish(result.pullRequests);
          recordResults(result.pullRequests);
        }).catch(() => {
          if (!current() || refreshVersionRef.current !== refreshAtStart) return;
          publish(pullRequests, true);
          recordResults(pullRequests);
          setError('Could not refresh linked PRs.');
        });
      }
    }).catch(() => {
      if (current() && (!enrich || !explicit.current)) setError(lastSaved.current !== null ? 'Could not refresh linked PRs.' : 'Could not load linked PRs.');
    });
  }, [sessionId, platform, onLinksLoaded, client]);
  const load = useCallback(() => {
    const active = explicit.current;
    if (!active) return readSaved();
    active.invalidated = true;
    return active.done;
  }, [readSaved]);
  const refresh = useCallback(() => {
    ++refreshVersionRef.current;
    const reconcile = async (clearError: boolean) => {
      try {
        // Only a saved read can update membership. An invalidation during
        // that read may refer to a change newer than the returned snapshot.
        do {
          active.invalidated = false;
          await readSaved(false, clearError);
        } while (mounted.current && explicit.current === active && active.invalidated);
      } finally {
        if (explicit.current === active) explicit.current = null;
      }
    };
    const isCurrent = () => {
      if (explicit.current !== active) return false;
      if (mounted.current) return true;
      explicit.current = null;
      return false;
    };
    const publish = beginLinkedPRRead(client);
    const done: Promise<void> = prWorkflowApi.links(sessionId, platform, true).then(({ pullRequests, snapshotStatus }) => {
      if (!isCurrent()) return;
      if (snapshotStatus) {
        publish(lastSaved.current ?? [], true);
        recordResults(lastSaved.current ?? []);
        return reconcile(true);
      }
      const saved = lastSaved.current;
      if (saved === null) openingMetadata.current = pullRequests;
      publish(pullRequests);
      recordResults(pullRequests);
      return reconcile(true);
    }, () => {
      if (!isCurrent()) return;
      publish(lastSaved.current ?? [], true);
      recordResults(lastSaved.current ?? []);
      setError('Could not refresh linked PRs.');
      return reconcile(false);
    });
    const active = { done, invalidated: false };
    explicit.current = active;
    return done;
  }, [sessionId, platform, readSaved, client]);
  useSessionLiveRefresh(sessionId, platform, load);
  useEffect(() => onPRMetadataUpdated(() => void load()), [load]);
  useEffect(() => {
    mounted.current = true;
    void load();
    const timer = window.setInterval(() => { if (document.visibilityState === 'visible') void load(); }, 60_000);
    return () => { mounted.current = false; window.clearInterval(timer); };
  }, [load, linksVersion]);
  useEffect(() => {
    if (lastRefresh.current === refreshVersion) return;
    lastRefresh.current = refreshVersion;
    void refresh();
  }, [refresh, refreshVersion]);
  const setActionError = (key: string, message?: string) => setActionErrors((current) => {
    const next = new Map(current);
    if (message) next.set(key, message); else next.delete(key);
    return next;
  });
  const setLinkBusy = (key: string, busy: boolean) => setBusyLinks((current) => {
    const next = new Set(current);
    if (busy) next.add(key); else next.delete(key);
    return next;
  });
  // Only the PR being changed is busy, so other PRs stay usable meanwhile.
  const run = async (link: PRLink, action: () => Promise<unknown>, reload = true) => {
    const key = linkKey(link);
    setLinkBusy(key, true); setActionError(key);
    try { await action(); if (mounted.current && reload) await load(); }
    catch (err) { if (mounted.current) setActionError(key, `PR #${link.number}: ${err instanceof Error ? err.message : 'PR action failed.'}`); }
    finally { if (mounted.current) setLinkBusy(key, false); }
  };
  const change = (link: PRLink, action: string) => prWorkflowApi.change(sessionId, platform, { action, number: link.number, host: link.remote.host, repo: link.remote.repo });
  const unlink = (link: PRLink) => run(link, async () => {
    await change(link, 'unlink');
    if (!mounted.current) return;
    // Drop reads that started before the unlink; they can still contain it.
    ++loadVersion.current;
    const remaining = (lastSaved.current ?? []).filter((saved) => linkKey(saved) !== linkKey(link));
    lastSaved.current = remaining;
    setLinks(remaining);
    onLinksLoaded?.(remaining);
  });
  // One at a time: a second task would replace the one being edited.
  const feedback = async (link: PRLink, action: string) => {
    setPreparing(true);
    await run(link, async () => { const result = await prWorkflowApi.feedback(sessionId, platform, link, action); if (mounted.current) setPrompt(result.prompt); });
    if (mounted.current) setPreparing(false);
  };
  const retry = () => { setError(''); setActionErrors(new Map()); void load(); };
  const linkErrors = savedLinks?.flatMap((link) => actionErrors.get(linkKey(link)) ?? []) ?? [];
  const warningText = [error, ...linkErrors].filter(Boolean).join(' ');
  const warning = warningText && <p role="alert">{warningText} <Button variant="ghost" onClick={retry}>Retry links</Button></p>;
  if (!visible) return <>{warning && <div className="oc-session-pr-warning">{warning}</div>}{renderPanel(null)}</>;
  if (savedLinks?.length === 0 && !error && !snapshotStatus) return renderPanel(null);
  const links = savedLinks?.map((link, index) => {
    const outcome = outcomes.get(linkKey(link));
    const lastKnown = !!snapshotStatus || (!!outcome && verification[index] === false);
    return {
      link: { ...(shared[index] ?? link), lastError: outcome?.lastError ?? link.lastError },
      pending: !shared[index] && !lastKnown,
      lastKnown,
    };
  }) ?? null;
  const finishedStatus = ({ link, pending }: NonNullable<typeof links>[number]) =>
    !pending && (link.pr.status === 'merged' || link.pr.status === 'closed') ? link.pr.status : null;
  const renderLink = (entry: NonNullable<typeof links>[number]) => {
    const { link, pending, lastKnown } = entry;
    const finished = finishedStatus(entry);
    const busy = busyLinks.has(linkKey(link));
    const { host, repo, type } = link.remote;
    const remoteLabel = `${host}/${repo}`;
    return <article className={`oc-session-pr${finished ? ' oc-session-pr-compact' : ''}`} key={linkKey(link)}>
      <a title={`#${link.number} ${link.pr.title}`} href={link.pr.url} target="_blank" rel="noreferrer noopener">#{link.number} {link.pr.title}</a>
      <div className="oc-session-pr-repo">
      {type === 'github' ? <Tooltip content={remoteLabel} contentClassName="oc-session-pr-remote-tooltip" contentTestId="linked-pr-remote-tooltip">
        <p className="oc-session-pr-meta" tabIndex={0}><i className="bi bi-github" role="img" aria-label={host} /> {repo}</p>
      </Tooltip> : <p className="oc-session-pr-meta" title={remoteLabel}>{remoteLabel}</p>}
      {!snapshotStatus && <ButtonGroup label={`PR #${link.number} actions`}>
        {(!finished || link.watching) && <IconButton variant="ghost" icon={link.watching ? 'bi-sign-stop' : 'bi-eye'} label={link.watching ? 'Stop watching' : 'Watch PR'} disabled={busy || (!link.watching && link.pr.status !== 'open' && link.pr.status !== 'draft')} onClick={() => void run(link, async () => {
          if (!link.watching && !await confirm({ title: 'Watch this PR?', description: 'Ocman will queue agent follow-ups when checks, review comments or conflicts change, even with the browser closed. This can use model credits. Existing comments are not replayed. Merging stays manual.', confirmLabel: 'Start watching' })) return;
          await change(link, link.watching ? 'unwatch' : 'watch');
        })} />}
        <IconButton variant="ghost" icon="bi-x-lg" label="Unlink" disabled={busy} onClick={() => void unlink(link)} />
      </ButtonGroup>}
      </div>
      {pending ? null : finished || lastKnown ? <div className="oc-session-pr-statuses"><PRStatusBadge status={link.pr.status} verification={lastKnown ? 'status-unverified' : 'verified'} showLabel /></div> : <LinkedPRStatus link={link} busy={busy} onMerge={() => void run(link, async () => {
        if (!await confirm({ title: `Merge PR #${link.number}?`, description: `Merge "${link.pr.title}" using the forge's default merge method. Current checks will be verified again before merging.`, confirmLabel: 'Merge PR' })) return;
        const merged = await prWorkflowApi.change(sessionId, platform, { action: 'merge', number: link.number, host: link.remote.host, repo: link.remote.repo, headSha: link.pr.headSha });
        if (merged) beginLinkedPRRead(client)([merged]);
        await refresh();
      }, false)}>
        <DropdownMenu>
          <DropdownMenuTrigger asChild disabled={busy || preparing}>
            <Button size="small" disabled={busy || preparing}>Fix <i className="bi bi-chevron-down" aria-hidden="true" /></Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem disabled={busy || preparing} onSelect={() => void feedback(link, 'feedback')}>Address feedback</DropdownMenuItem>
            <DropdownMenuItem disabled={busy || preparing} onSelect={() => void feedback(link, 'checks')}>Fix failing checks</DropdownMenuItem>
            <DropdownMenuItem disabled={busy || preparing} onSelect={() => void feedback(link, 'conflicts')}>Resolve conflicts</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </LinkedPRStatus>}
      {link.lastError && <p role="status">{link.lastError}</p>}
    </article>;
  };
  return renderPanel(<section className="oc-session-prs" aria-label="Linked pull requests">
    {warning}
    {!warning && (snapshotStatus || links === null) && <p role="status">{snapshotStatus ? prSnapshotMessage[snapshotStatus] : 'Loading linked PRs…'}</p>}
    {snapshotStatus && !!links?.length && <p role="status">Showing last known linked pull requests.</p>}
    {links?.filter((entry) => !finishedStatus(entry)).map(renderLink)}
    {(['merged', 'closed'] as const).map((status) => {
      const group = links?.filter((entry) => finishedStatus(entry) === status);
      return group?.length ? <div key={status} className="oc-session-pr-group" role="region" aria-label={status === 'merged' ? 'Merged PRs' : 'Closed PRs'}>
        {group.map(renderLink)}
      </div> : null;
    })}
    {prompt !== null && <Modal label="Review feedback task" onClose={() => setPrompt(null)}><ModalHeader title="Review feedback task" closeLabel="Close feedback task" onClose={() => setPrompt(null)} /><p>Review this task before copying it into your session. Nothing has been sent.</p><TextareaField aria-label="PR feedback task" value={prompt} onChange={(event) => setPrompt(event.target.value)} rows={14} /><ModalFooter label="Feedback task actions"><CopyButton text={prompt} label="Copy task" /><Button onClick={() => setPrompt(null)}>Close</Button></ModalFooter></Modal>}
  </section>);
}
