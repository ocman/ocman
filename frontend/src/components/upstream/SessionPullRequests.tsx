import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { Button, ButtonGroup, TextareaField } from '../Control';
import { Modal } from '../Modal';
import { ModalHeader } from '../ModalHeader';
import { ModalFooter } from '../ModalFooter';
import { CopyButton } from '../CopyButton';
import { IconButton } from '../IconButton';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../DropdownMenu';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
import { useConfirm } from '../../lib/useConfirm';
import { useSessionLiveRefresh } from '../../lib/useSessionLiveRefresh';
import { LinkedPRStatus } from './LinkedPRStatus';
import './SessionPullRequests.css';

interface Props { sessionId: string; platform: string; linksVersion?: number; refreshVersion?: number; onLinksLoaded?: (links: PRLink[]) => void }
export function SessionPullRequests(props: Props) {
  return <SessionLinks key={`${props.platform}:${props.sessionId}`} {...props} />;
}

function SessionLinks({ sessionId, platform, linksVersion, refreshVersion = 0, onLinksLoaded }: Props) {
  const [links, setLinks] = useState<PRLink[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [prompt, setPrompt] = useState<string | null>(null);
  const [mergedExpanded, setMergedExpanded] = useState(false);
  const mergedId = useId();
  const mounted = useRef(true);
  const loadVersion = useRef(0);
  const lastSaved = useRef<string | null>(null);
  const lastRefresh = useRef(refreshVersion);
  const confirm = useConfirm();
  const load = useCallback((refresh = false) => {
    const version = ++loadVersion.current;
    const current = () => mounted.current && version === loadVersion.current;
    return prWorkflowApi.links(sessionId, platform, refresh).then(({ pullRequests }) => {
      if (!current()) return;
      setError('');
      // Re-reading an unchanged snapshot must not replace live metadata with
      // older saved status while the next forge request runs.
      const saved = refresh ? null : JSON.stringify(pullRequests);
      if (refresh || saved !== lastSaved.current) {
        setLinks(pullRequests);
        onLinksLoaded?.(pullRequests);
      }
      if (!refresh) lastSaved.current = saved;
      if (!refresh && pullRequests.length > 0) {
        void prWorkflowApi.metadata(sessionId, platform).then((result) => {
          if (current()) setLinks(result.pullRequests);
        }).catch(() => {
          if (current()) setError('Could not refresh linked PRs.');
        });
      }
    }).catch(() => {
      if (current()) setError(refresh || lastSaved.current !== null ? 'Could not refresh linked PRs.' : 'Could not load linked PRs.');
    });
  }, [sessionId, platform, onLinksLoaded]);
  useSessionLiveRefresh(sessionId, platform, load);
  useEffect(() => {
    mounted.current = true;
    void load();
    const timer = window.setInterval(() => { if (document.visibilityState === 'visible') void load(); }, 60_000);
    return () => { mounted.current = false; window.clearInterval(timer); };
  }, [load, linksVersion]);
  useEffect(() => {
    if (lastRefresh.current === refreshVersion) return;
    lastRefresh.current = refreshVersion;
    void load(true);
  }, [load, refreshVersion]);
  const run = async (action: () => Promise<unknown>, reload = true) => {
    setBusy(true); setError('');
    try { await action(); if (mounted.current && reload) await load(); }
    catch (err) { if (mounted.current) setError(err instanceof Error ? err.message : 'PR action failed.'); }
    finally { if (mounted.current) setBusy(false); }
  };
  const change = (link: PRLink, action: string) => prWorkflowApi.change(sessionId, platform, { action, number: link.number, host: link.remote.host, repo: link.remote.repo });
  const feedback = (link: PRLink, action: string) => run(async () => { const result = await prWorkflowApi.feedback(sessionId, platform, link, action); if (mounted.current) setPrompt(result.prompt); });
  if (links?.length === 0 && !error) return null;
  const mergedLinks = links?.filter((link) => link.pr.status === 'merged') ?? [];
  const renderLink = (link: PRLink) => <article className="oc-session-pr" key={`${link.remote.host}/${link.remote.repo}/${link.number}`}>
      <a href={link.pr.url} target="_blank" rel="noreferrer noopener">#{link.number} {link.pr.title}</a>
      <div className="oc-session-pr-repo">
      <p className="oc-session-pr-meta">{link.remote.host}/{link.remote.repo}</p>
      <ButtonGroup label={`PR #${link.number} actions`}>
        <IconButton variant="ghost" icon={link.watching ? 'bi-sign-stop' : 'bi-eye'} label={link.watching ? 'Stop watching' : 'Watch PR'} disabled={busy || (!link.watching && link.pr.status !== 'open' && link.pr.status !== 'draft')} onClick={() => void run(async () => {
          if (!link.watching && !await confirm({ title: 'Watch this PR?', description: 'Ocman will queue agent follow-ups when checks, review comments or conflicts change, even with the browser closed. This can use model credits. Existing comments are not replayed. Merging stays manual.', confirmLabel: 'Start watching' })) return;
          await change(link, link.watching ? 'unwatch' : 'watch');
        })} />
        <IconButton variant="ghost" icon="bi-x-lg" label="Unlink" disabled={busy} onClick={() => void run(() => change(link, 'unlink'))} />
      </ButtonGroup>
      </div>
      <LinkedPRStatus link={link} busy={busy} onMerge={() => void run(async () => {
        if (!await confirm({ title: `Merge PR #${link.number}?`, description: `Merge "${link.pr.title}" using the forge's default merge method. Current checks will be verified again before merging.`, confirmLabel: 'Merge PR' })) return;
        await prWorkflowApi.change(sessionId, platform, { action: 'merge', number: link.number, host: link.remote.host, repo: link.remote.repo, headSha: link.pr.headSha });
        await load(true);
      }, false)}>
        <DropdownMenu>
          <DropdownMenuTrigger asChild disabled={busy}>
            <Button size="small" disabled={busy}>Fix <i className="bi bi-chevron-down" aria-hidden="true" /></Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem disabled={busy} onSelect={() => void feedback(link, 'feedback')}>Address feedback</DropdownMenuItem>
            <DropdownMenuItem disabled={busy} onSelect={() => void feedback(link, 'checks')}>Fix failing checks</DropdownMenuItem>
            <DropdownMenuItem disabled={busy} onSelect={() => void feedback(link, 'conflicts')}>Resolve conflicts</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </LinkedPRStatus>
      {link.lastError && <p role="status">{link.lastError}</p>}
    </article>;
  return <section className="oc-session-prs" aria-label="Linked pull requests">
    {error && <p role="alert">{error} <Button variant="ghost" onClick={() => void run(load, false)}>Retry links</Button></p>}
    {links === null && !error && <p role="status">Loading linked PRs…</p>}
    {links?.filter((link) => link.pr.status !== 'merged').map(renderLink)}
    {mergedLinks.length > 0 && <>
      <Button variant="ghost" size="small" aria-expanded={mergedExpanded} aria-controls={mergedId} onClick={() => setMergedExpanded((expanded) => !expanded)}>
        <i className={`bi bi-chevron-${mergedExpanded ? 'down' : 'right'}`} aria-hidden="true" /> Merged PRs ({mergedLinks.length})
      </Button>
      {mergedExpanded && <div id={mergedId} className="oc-session-pr-merged" role="region" aria-label="Merged PRs">{mergedLinks.map(renderLink)}</div>}
    </>}
    {prompt !== null && <Modal label="Review feedback task" onClose={() => setPrompt(null)}><ModalHeader title="Review feedback task" closeLabel="Close feedback task" onClose={() => setPrompt(null)} /><p>Review this task before copying it into your session. Nothing has been sent.</p><TextareaField aria-label="PR feedback task" value={prompt} onChange={(event) => setPrompt(event.target.value)} rows={14} /><ModalFooter label="Feedback task actions"><CopyButton text={prompt} label="Copy task" /><Button onClick={() => setPrompt(null)}>Close</Button></ModalFooter></Modal>}
  </section>;
}
