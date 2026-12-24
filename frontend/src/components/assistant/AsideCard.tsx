import { useEffect, useId, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import './AsideCard.css';
import { asideName, keepReplyDraft, replyDraft, useAsidesContext, type Aside, type AsideExchange, type AsideOperation, type AsidesContextValue } from '../../lib/asides';
import { answeredThrough } from '../../lib/asideShares';
import { formatCount, formatExactDate } from '../../lib/format';
import { useIsPhone } from '../../lib/useIsPhone';
import { Button, TextareaField } from '../Control';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../DropdownMenu';
import { InlineAlert } from '../InlineAlert';
import { MarkdownContent } from './MarkdownText';

/** Replies after which a session of its own is the better place. */
const LONG_THREAD = 5;

/** A side question in the transcript. Teal and dashed means aside; words say it too. */
export function AsideCard({ number }: { number: number }) {
  const context = useAsidesContext();
  const aside = context?.byNumber.get(number);
  return context && aside ? <Card context={context} aside={aside} /> : null;
}

function Card({ context, aside }: { context: AsidesContextValue; aside: Aside }) {
  const name = asideName(aside.number);
  const draftKey = `${context.scope}:${aside.number}`;
  const [collapsed, setCollapsed] = useState(false);
  const [replying, setReplying] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const root = useRef<HTMLElement>(null);
  const bodyId = useId();
  const phone = useIsPhone();
  // The control that was used can disappear with its state; keep focus on the card.
  const refocus = useRef(false);
  useEffect(() => {
    if (!refocus.current || busy) return;
    refocus.current = false;
    root.current?.focus({ preventScroll: true });
  });

  const run = (operation: AsideOperation, question?: string) => act(() => context.operate(aside.number, operation, question));
  const act = async (request: () => Promise<unknown>) => {
    if (busy) return false;
    setBusy(true);
    setError('');
    try {
      await request();
      refocus.current = true;
      return true;
    } catch (reason) {
      setError(reason instanceof Error && reason.message ? reason.message : 'That did not work. Try again.');
      return false;
    } finally {
      setBusy(false);
    }
  };

  const problem = error && <InlineAlert compact>{error}</InlineAlert>;
  if (aside.dismissed) return <section ref={root} tabIndex={-1} className="oc-aside-dismissed" data-aside={aside.number} aria-label={`${name}, dismissed side question`}>
    <span>{name} dismissed · </span>
    <Button type="button" variant="link" size="compact" className="oc-aside-link" disabled={busy} aria-label={`Show ${name}`} onClick={() => { void run('restore'); }}>Show</Button>
    {problem}
  </section>;

  const latest = aside.exchanges.at(-1);
  const replies = aside.exchanges.length - 1;
  const answered = answeredThrough(aside);
  const { onContinue } = context;
  const canContinue = answered > 0 && !!onContinue;
  const continueAsSession = () => { if (onContinue) void act(() => onContinue(aside.number)); };
  const dismiss = () => { void run('dismiss'); };
  return <section ref={root} tabIndex={-1} className="oc-aside" data-aside={aside.number} aria-label={`${name}, side question`}>
    <header className="oc-aside-header">
      <span className="oc-aside-tag">{name}</span>
      <span className="oc-aside-kind">Side question</span>
      <Visibility shared={aside.sharedThrough ?? 0} answered={answered} />
      <span className="oc-aside-end">
        {collapsed && replies > 0 && <span>{formatCount(replies, 'reply', 'replies')}</span>}
        <AsideStatus exchange={latest} />
        <Button type="button" size="compact" className="oc-aside-toggle" aria-expanded={!collapsed} aria-controls={bodyId}
          aria-label={`${collapsed ? 'Expand' : 'Collapse'} ${name}`} onClick={() => setCollapsed(!collapsed)}>
          <i className={`bi bi-chevron-${collapsed ? 'down' : 'up'}`} aria-hidden="true" />
        </Button>
      </span>
    </header>
    <div id={bodyId} className="oc-aside-body">
      {collapsed ? <Question text={aside.exchanges[0]?.question ?? ''} /> : <>
        <Thread exchanges={aside.exchanges} sharedThrough={aside.sharedThrough} />
        {problem}
        {replying && latest?.status === 'answered' && <ReplyForm name={name} draftKey={draftKey} busy={busy}
          onClose={() => { setReplying(false); refocus.current = true; }}
          onSend={async (question) => { if (await run('reply', question)) { keepReplyDraft(draftKey, ''); setReplying(false); } }} />}
        {replies >= LONG_THREAD && canContinue && latest?.status === 'answered' && <p className="oc-aside-hint">This side question is getting long. Continue it as a session to give it tools and its own conversation.</p>}
        <div className="oc-aside-actions">
          {latest?.status === 'answering' && <Button type="button" size="small" className="oc-aside-end" disabled={busy} aria-label={`Stop ${name}`} onClick={() => { void run('stop'); }}>
            <i className="bi bi-stop-fill" aria-hidden="true" /> Stop
          </Button>}
          {latest?.status === 'answered' && context.canAsk && !replying && <Button type="button" size="small" className="oc-aside-primary" aria-label={`Reply to ${name}`} onClick={() => setReplying(true)}>
            <i className="bi bi-reply" aria-hidden="true" /> Reply
          </Button>}
          {latest?.status === 'failed' && context.canAsk && <Button type="button" size="small" className="oc-aside-primary" disabled={busy} aria-label={`Retry ${name}`} onClick={() => { void run('retry'); }}>
            <i className="bi bi-arrow-clockwise" aria-hidden="true" /> Retry
          </Button>}
          {latest?.status !== 'answering' && <>
            {answered > 0 && context.onUse && <Button type="button" size="small" className="oc-aside-use" aria-label={`Use ${name} in main thread`} onClick={() => setError(context.onUse?.(aside.number) ?? '')}>
              <i className="bi bi-at" aria-hidden="true" /> {phone ? 'Use in main' : 'Use in main thread'}
            </Button>}
            {!phone && canContinue && <Button type="button" size="small" disabled={busy} aria-label={`Continue ${name} as session`} onClick={continueAsSession}>
              <i className="bi bi-box-arrow-up-right" aria-hidden="true" /> Continue as session
            </Button>}
            {phone ? <DropdownMenu>
              <DropdownMenuTrigger asChild><Button type="button" size="small" className="oc-aside-end" disabled={busy} aria-label={`More actions for ${name}`}><i className="bi bi-three-dots" aria-hidden="true" /> More</Button></DropdownMenuTrigger>
              <DropdownMenuContent>{canContinue && <DropdownMenuItem onSelect={continueAsSession}>Continue as session</DropdownMenuItem>}<DropdownMenuItem onSelect={dismiss}>Dismiss</DropdownMenuItem></DropdownMenuContent>
            </DropdownMenu> : <Button type="button" size="small" className="oc-aside-end" disabled={busy} aria-label={`Dismiss ${name}`} onClick={dismiss}>Dismiss</Button>}
          </>}
        </div>
      </>}
    </div>
  </section>;
}

function Visibility({ shared, answered }: { shared: number; answered: number }) {
  if (!shared) return <span className="oc-aside-isolation"><i className="bi bi-eye-slash" aria-hidden="true" /> Not seen by the main agent</span>;
  return <span className="oc-aside-isolation oc-aside-is-shared"><i className="bi bi-check2" aria-hidden="true" /> {shared < answered ? 'Partly shared with the main agent' : 'Shared with the main agent'}</span>;
}

function AsideStatus({ exchange }: { exchange: AsideExchange | undefined }) {
  if (!exchange) return null;
  const at = exchange.finishedAt ?? exchange.askedAt;
  return <span role="status" className={`oc-aside-status oc-aside-status-${exchange.status}`}>
    {exchange.status === 'answering' && <><span className="oc-spinner" aria-hidden="true" /> Answering…</>}
    {exchange.status === 'failed' && <><i className="bi bi-exclamation-triangle" aria-hidden="true" /> Failed</>}
    {exchange.status === 'answered' && <><span className="oc-aside-sr">Answered </span><time dateTime={new Date(at).toISOString()} title={formatExactDate(at)}>
      {new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</time></>}
  </span>;
}

function Question({ text }: { text: string }) {
  return <div className="oc-aside-row"><span className="oc-aside-who">You</span><div className="oc-aside-question">{text}</div></div>;
}

function Thread({ exchanges, sharedThrough }: { exchanges: AsideExchange[]; sharedThrough?: number }) {
  const [showAll, setShowAll] = useState(false);
  const recent = useIsPhone() ? 1 : 2;
  const hidden = showAll ? 0 : Math.max(0, exchanges.length - recent);
  // IDs count from 1. The owner leaves out the oldest text of very long histories.
  const missing = (exchanges[0]?.id ?? 1) - 1;
  return <>
    {hidden === 0 && missing > 0 && <p className="oc-aside-missing">{formatCount(missing, 'earlier exchange is', 'earlier exchanges are')} not shown.</p>}
    {hidden > 0 && <Button type="button" variant="link" size="compact" className="oc-aside-link oc-aside-earlier" onClick={() => setShowAll(true)}>Show {hidden * 2} earlier messages</Button>}
    {exchanges.slice(hidden).map((exchange) => <div key={exchange.id} className="oc-aside-exchange">
      <Question text={exchange.question} />
      {exchange.answer && <div className="oc-aside-row"><span className="oc-aside-who">btw</span>
        <div className="oc-aside-answer oc-md"><MarkdownContent text={exchange.answer} factoryCards={false} /></div></div>}
      {exchange.status === 'failed' && <p className="oc-aside-error">{exchange.error || 'This side question was not answered.'}</p>}
      {exchange.id === sharedThrough && exchange.id !== exchanges.at(-1)?.id && <p className="oc-aside-marker">Shared up to here</p>}
    </div>)}
  </>;
}

function ReplyForm({ name, draftKey, busy, onSend, onClose }: {
  name: string; draftKey: string; busy: boolean; onSend: (question: string) => Promise<void>; onClose: () => void;
}) {
  const [text, setText] = useState(() => replyDraft(draftKey));
  const input = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    const el = input.current;
    el?.form?.scrollIntoView({ block: 'nearest' });
    el?.focus({ preventScroll: true });
    el?.setSelectionRange(el.value.length, el.value.length);
  }, []);
  const change = (value: string) => { setText(value); keepReplyDraft(draftKey, value); };
  const send = (event?: FormEvent) => {
    event?.preventDefault();
    if (text.trim() && !busy) void onSend(text.trim());
  };
  const onKeyDown = (event: KeyboardEvent) => {
    // Handled here, so it neither interrupts the main agent nor leaves the page,
    // even when it only cancels text composition.
    if (event.key === 'Escape') event.stopPropagation();
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Escape') { event.preventDefault(); onClose(); }
    if (event.key === 'Enter' && !event.shiftKey) { event.preventDefault(); send(); }
  };
  return <form className="oc-aside-reply" data-hold-scroll="" onSubmit={send}>
    <TextareaField ref={input} rows={1} value={text} aria-label={`Reply to ${name}`} placeholder={`Reply to ${name}…`} readOnly={busy}
      autoComplete="off" onChange={(event) => change(event.target.value)} onKeyDown={onKeyDown} />
    <Button type="submit" disabled={busy || !text.trim()} aria-busy={busy}>Send to {name}</Button>
  </form>;
}
