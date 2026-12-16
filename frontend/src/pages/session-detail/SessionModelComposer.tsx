import { useEffect, useRef, useState, type ComponentProps } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Composer, type AttachedImage } from '../../components/assistant/Composer';
import { InlineAlert } from '../../components/InlineAlert';
import { useMachinePlatforms } from '../../lib/useCapabilities';
import { useConfirm } from '../../lib/useConfirm';
import type { AttachedFileRef } from '../../components/assistant/useComposerAttachments';
import type { SwitchConfirmation } from './platformSwitchSend';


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


type Attachments = { images: AttachedImage[]; files: AttachedFileRef[] };
/** A failed prompt whose switch committed, waiting for the composer the new platform remounts. */
type Retry = { platform: string; error: string; attachments: Attachments };
// Module scope outlives the platform-keyed page boundaries; keyed by conversation.
const retries = new Map<string, Retry>();
// Counts composer mounts per conversation; a submission's recovery belongs to the mount that sent it.
const mounts = new Map<string, number>();

class SwitchCancelled extends Error {
  constructor() { super('Platform switch cancelled'); }
}

export function SessionModelComposer({ sessionId, platform, directory, owner, composer, onAdoptPlatform }: Props) {
  const confirm = useConfirm();
  const [, setSearch] = useSearchParams();
  const platforms = useMachinePlatforms(owner);
  const handoff = platforms.find(p => p.id === platform)?.capabilities.handoff;
  const [retry] = useState(() => {
    const pending = retries.get(sessionId);
    return pending?.platform === platform ? pending : undefined;
  });
  useEffect(() => { if (retry) retries.delete(sessionId); }, [retry, sessionId]);
  const attachments = useRef<Attachments>(retry?.attachments ?? { images: [], files: [] });
  const [error, setError] = useState(retry?.error ?? '');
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
    mounts.set(sessionId, (mounts.get(sessionId) ?? 0) + 1);
    const controller = new AbortController();
    unmounted.current = controller;
    return () => { mounted.current = false; controller.abort(); };
  }, [sessionId]);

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

  async function send(text: string, images?: AttachedImage[], queue?: boolean, files?: File[]) {
    const next = latest.current?.from === platform ? latest.current : null;
    setError('');
    if (!next) return composer.onSend?.(text, images, queue, files);
    setSending(true);
    const generation = mounts.get(sessionId);
    try {
      const { sendWithSwitch } = await import('./platformSwitchSend');
      let confirm: string | undefined;
      for (;;) {
        const result = await sendWithSwitch({ sessionId, platform, switchTo: next.platform, confirm, message: text,
          images, queue, model: next.model, reasoning: next.reasoning || undefined });
        if (result.kind === 'queued') {
          retries.delete(sessionId);
          setTarget(null);
          return;
        }
        if (result.kind === 'sent') break;
        if (!await confirmSwitch(next.platform, result.confirmation)) throw new SwitchCancelled();
        confirm = result.confirmation.token;
      }
      retries.delete(sessionId);
      adopt(next, next.platform);
    } catch (reason) {
      // The composer keeps the draft and attachments whenever this rejects.
      const message = reason instanceof SwitchCancelled ? '' : reason instanceof Error && reason.message ? reason.message : 'Could not switch platforms';
      // SwitchSendError, checked structurally to keep its module lazy.
      const raw = (reason as { switched?: unknown } | null)?.switched;
      const switched = typeof raw === 'string' && raw ? raw : '';
      // Adopting the platform remounts this composer, and a conversation left
      // mid-send is reopened later: either way the next mount takes the retry.
      // A composer reopened since this send holds a newer draft and must not inherit it.
      const owned = mounted.current || mounts.get(sessionId) === generation;
      if (owned && (switched || !mounted.current)) retries.set(sessionId, { platform: switched || platform, error: message, attachments: attachments.current });
      if (switched) adopt(next, switched);
      if (message) setError(message);
      throw reason;
    } finally {
      setSending(false);
    }
  }

  return <>
    {error && <InlineAlert>{error}</InlineAlert>}
    {target && <InlineAlert compact tone="warning" retryLabel="Keep current platform" retrying={sending} onRetry={() => setTarget(null)}>
      {sending ? `Switching to ${nameOf(target.platform)}…` : !composer.isRunning || handoff?.interruptRestart
        ? `Sending switches this conversation to ${nameOf(target.platform)}.` : handoff?.queueSwitch
          ? `Sending queues a switch to ${nameOf(target.platform)} after this turn.` : `Wait for this turn to finish to switch to ${nameOf(target.platform)}.`}
    </InlineAlert>}
    <Composer {...composer} platform={platform} onSend={send} queueUnavailable={target && !handoff?.queueSwitch ? 'This platform cannot queue a switch.' : composer.queueUnavailable}
      initialAttachments={retry?.attachments ?? composer.initialAttachments}
      onAttachmentsChange={next => { attachments.current = next; composer.onAttachmentsChange?.(next); }}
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
