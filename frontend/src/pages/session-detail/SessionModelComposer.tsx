import { asideReferences } from '../../lib/asideShares';
import { SendRefusedError } from '../../lib/sendRefused';
import { useEffect, useRef, useState, type ComponentProps } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Composer, type AttachedImage } from '../../components/assistant/Composer';
import { InlineAlert } from '../../components/InlineAlert';
import { useMachinePlatforms } from '../../lib/useCapabilities';
import { queueSessionModel } from '../../lib/sessionModel';
import { useConfirm } from '../../lib/useConfirm';
import type { SwitchConfirmation } from './platformSwitchSend';
import { discardDraft, saveDraft } from '../../lib/composerDraft';
import { type Attachments, dropRetry, keepRetry, noteAttachmentEdit, openComposer, submission, takeRetry } from './switchRecovery';


type Props = {
  sessionId: string;
  platform: string;
  directory: string;
  owner: string;
  composer: ComponentProps<typeof Composer>;
  /** Applies the destination's model and effort for the platform the page is about to show. */
  onAdoptPlatform?: (platform: string, model: string, reasoning: string) => void;
};

/** Another platform's model, applied by the next send. */
type Target = { from: string; platform: string; model: string; reasoning: string };



class SwitchCancelled extends Error {
  constructor() { super('Platform switch cancelled'); }
}

export function SessionModelComposer({ sessionId, platform, directory, owner, composer, onAdoptPlatform }: Props) {
  const confirm = useConfirm();
  const [, setSearch] = useSearchParams();
  const platforms = useMachinePlatforms(owner);
  const handoff = platforms.find(p => p.id === platform)?.capabilities.handoff;
  // A recovery handed over at mount, or later to this open composer (which remounts its Composer to show it).
  const [retry, setRetry] = useState(() => takeRetry(sessionId, platform));
  const currentRetry = useRef(retry);
  const [recoveries, setRecoveries] = useState(0);
  useEffect(() => { if (retry) dropRetry(sessionId); }, [retry, sessionId]);
  const apart = retry?.apart;
  const attachments = useRef<Attachments>(!apart && retry?.attachments || { images: [], files: [] });
  const [error, setError] = useState(retry?.error ?? '');
  useEffect(() => openComposer(sessionId, platform, next => {
    currentRetry.current = next;
    if (!next.apart) {
      attachments.current = next.attachments;
      setRecoveries(count => count + 1);
    }
    setRetry(next);
    setError(next.error);
  }), [sessionId, platform]);
  const [stored, setStored] = useState<Target | null>(null);
  // Latest target, so an effort picked in the same tick as its model applies to it.
  const latest = useRef<Target | null>(null);
  const setTarget = (next: Target | null) => { latest.current = next; setStored(next); };
  // A target picked on an earlier platform no longer describes a switch.
  const target = stored?.from === platform ? stored : null;
  const [sending, setSending] = useState(false);
  const nameOf = (id: string) => platforms.find(p => p.id === id)?.displayName || id;
  // A receipt that arrives after the user left this conversation must not touch the route they are on now.
  const mounted = useRef(false);
  // Unmounting settles an open switch confirmation as cancelled.
  const unmounted = useRef<AbortController | null>(null);
  useEffect(() => {
    mounted.current = true;
    const controller = new AbortController();
    unmounted.current = controller;
    return () => { mounted.current = false; controller.abort(); };
  }, [sessionId]);

  // Replaces the newer draft with the failed prompt the user asked back.
  async function restore() {
    const signal = unmounted.current?.signal;
    if (!retry?.apart || !signal || signal.aborted) return;
    const replace = await confirm({ title: 'Replace current draft?',
      description: 'Restoring the failed message will replace your current text and attachments.',
      confirmLabel: 'Replace draft', destructive: true, signal });
    if (!replace || signal.aborted || currentRetry.current !== retry) return;
    const key = composer.draftKey ?? sessionId;
    discardDraft(key);
    saveDraft(key, retry.apart.text);
    attachments.current = retry.attachments;
    currentRetry.current = { ...retry, apart: undefined };
    setRetry(currentRetry.current);
    setError('');
    setRecoveries(count => count + 1);
  }

  function pick(model: string, next?: string) {
    if (sending) return;
    setError('');
    if (!next) { setError('This model has no available connection.'); return; }
    if (next === platform) { setTarget(null); composer.onModelChange?.(model); return; }
    setTarget({ from: platform, platform: next, model, reasoning: '' });
  }

  async function confirmSwitch(next: string, confirmation: SwitchConfirmation) {
    const signal = unmounted.current?.signal;
    if (!signal || signal.aborted) return false;
    // Switching sends are rare; keep the details off the cold thread load.
    const { SwitchConfirmDetails } = await import('./SwitchConfirmDialog');
    return confirm({ title: `Switch to ${nameOf(next)}?`, description: 'Your message is sent after the switch.',
      details: <SwitchConfirmDetails confirmation={confirmation} />, confirmLabel: 'Switch and send',
      destructive: confirmation.items.some(item => item.action === 'stop'), signal });
  }

  function adopt(next: Target, switched: string) {
    if (!mounted.current) return;
    setTarget(null);
    if (onAdoptPlatform) onAdoptPlatform(switched, next.model, next.reasoning);
    else {
      composer.onAgentChange?.('');
      composer.onModelChange?.(next.model);
      composer.onReasoningChange?.(next.reasoning);
    }
    setSearch(query => { query.set('platform', switched); return query; }, { replace: true });
  }

  async function send(text: string, images?: AttachedImage[], queue?: boolean, files?: File[], sendId?: string) {
    const next = latest.current?.from === platform ? latest.current : null;
    setError('');
    if (!next) return composer.onSend?.(text, images, queue, files, sendId);
    setSending(true);
    const draftKey = composer.draftKey ?? sessionId;
    const started = submission(sessionId, draftKey);
    // The prompt as typed: the composer appends uploaded file references after it.
    const plain = files?.length || attachments.current.files.length ? text.replace(/(^|\n\n)Attached files saved on disk:\n[\s\S]*$/, '') : text;
    try {
      const { sendWithSwitch } = await import('./platformSwitchSend');
      let confirm: string | undefined;
      for (;;) {
        const result = await sendWithSwitch({ sessionId, platform, switchTo: next.platform, confirm, message: text,
          images, queue, model: next.model, reasoning: next.reasoning || undefined, shareAsides: asideReferences(text).length > 0 || undefined });
        if (result.kind === 'queued') {
          queueSessionModel(sessionId, next.platform, next.model);
          dropRetry(sessionId);
          setTarget(null);
          return;
        }
        if (result.kind === 'sent') break;
        if (!await confirmSwitch(next.platform, result.confirmation)) throw new SwitchCancelled();
        confirm = result.confirmation.token;
      }
      dropRetry(sessionId);
      adopt(next, next.platform);
    } catch (reason) {
      // The composer keeps the draft and attachments whenever this rejects.
      const message = reason instanceof SwitchCancelled ? '' : reason instanceof Error && reason.message ? reason.message : 'Could not switch platforms';
      // SwitchSendError, checked structurally to keep its module lazy.
      const raw = (reason as { switched?: unknown } | null)?.switched;
      const switched = typeof raw === 'string' && raw ? raw : '';
      // Adopting the platform remounts this composer, and a conversation left
      // mid-send is reopened later: either way the next mount takes the retry.
      // A composer edited since this send holds a newer draft: the failed prompt is kept apart from it.
      const apart = !mounted.current && !started.untouched();
      if (switched || !mounted.current) keepRetry(sessionId, { platform: switched || platform, error: message,
        attachments: attachments.current, ...(apart ? { apart: { text: plain } } : {}) }, mounted.current);
      if (switched) adopt(next, switched);
      if (message && !(reason instanceof SendRefusedError)) setError(message); // the composer shows a refusal
      throw reason;
    } finally {
      setSending(false);
    }
  }

  return <>
    {error && (apart ? <InlineAlert retryLabel="Restore failed message" onRetry={restore}>{error}</InlineAlert> : <InlineAlert>{error}</InlineAlert>)}
    {target && <InlineAlert compact tone="warning" retryLabel="Keep current platform" retrying={sending} onRetry={() => setTarget(null)}>
      {sending ? `Switching to ${nameOf(target.platform)}…` : !composer.isRunning || handoff?.interruptRestart
        ? `Sending switches this conversation to ${nameOf(target.platform)}.` : handoff?.queueSwitch
          ? `Sending queues a switch to ${nameOf(target.platform)} after this turn.` : `Wait for this turn to finish to switch to ${nameOf(target.platform)}.`}
    </InlineAlert>}
    <Composer key={recoveries} {...composer} platform={platform} onSend={send} queueUnavailable={target && !handoff?.queueSwitch ? 'This platform cannot queue a switch.' : composer.queueUnavailable}
      initialAttachments={!apart && retry?.attachments || composer.initialAttachments}
      onAttachmentsChange={next => { attachments.current = next; noteAttachmentEdit(sessionId); composer.onAttachmentsChange?.(next); }}
      selectedModel={target ? target.model : composer.selectedModel}
      selectedAgent={target ? '' : composer.selectedAgent}
      selectedReasoning={target ? target.reasoning : composer.selectedReasoning}
      sessionPicker={{ owner, platform, directory, frozen: sending || !!composer.disabled, select: pick, error: setError }}
      onReasoningChange={level => {
        const current = latest.current?.from === platform ? latest.current : null;
        if (current) setTarget({ ...current, reasoning: level });
        else composer.onReasoningChange?.(level);
      }} />
  </>;
}
