import { lazy, Suspense, useEffect, useRef, useState, type ComponentProps } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Composer, type AttachedImage } from '../../components/assistant/Composer';
import { InlineAlert } from '../../components/InlineAlert';
import { useMachinePlatforms } from '../../lib/useCapabilities';
import type { AttachedFileRef } from '../../components/assistant/useComposerAttachments';
import type { SwitchConfirmation } from './platformSwitchSend';

// Switching sends are rare; keep their request and dialog off the cold thread load.
const SwitchConfirmDialog = lazy(() => import('./SwitchConfirmDialog').then(m => ({ default: m.SwitchConfirmDialog })));

type Props = {
  sessionId: string;
  platform: string;
  directory: string;
  owner: string;
  composer: ComponentProps<typeof Composer>;
};

/** Another platform's model, applied by the next send. */
type Target = { from: string; platform: string; model: string; reasoning: string };


type Attachments = { images: AttachedImage[]; files: AttachedFileRef[] };
/** A failed prompt whose switch committed, waiting for the composer the new platform remounts. */
type Retry = { platform: string; error: string; attachments: Attachments };
// Module scope outlives the platform-keyed page boundaries; keyed by conversation.
const retries = new Map<string, Retry>();

class SwitchCancelled extends Error {
  constructor() { super('Platform switch cancelled'); }
}

export function SessionModelComposer({ sessionId, platform, directory, owner, composer }: Props) {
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
  const [stored, setTarget] = useState<Target | null>(null);
  // A target picked on an earlier platform no longer describes a switch.
  const target = stored?.from === platform ? stored : null;
  const [sending, setSending] = useState(false);
  const [prompt, setPrompt] = useState<{ platform: string; confirmation: SwitchConfirmation; settle: (ok: boolean) => void } | null>(null);
  const nameOf = (id: string) => platforms.find(p => p.id === id)?.displayName || id;
  // A receipt that arrives after the user left this conversation must not touch the route they are on now.
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  function pick(model: string, next?: string) {
    if (sending) return;
    setError('');
    if (!next) { setError('This model has no available connection.'); return; }
    if (next === platform) { setTarget(null); composer.onModelChange?.(model); return; }
    setTarget({ from: platform, platform: next, model, reasoning: '' });
  }

  function confirmSwitch(next: string, confirmation: SwitchConfirmation) {
    return new Promise<boolean>(resolve => setPrompt({ platform: next, confirmation, settle: ok => { setPrompt(null); resolve(ok); } }));
  }

  function adopt(next: Target, switched: string) {
    if (!mounted.current) return;
    setTarget(null);
    composer.onAgentChange?.('');
    composer.onModelChange?.(next.model);
    composer.onReasoningChange?.(next.reasoning);
    setSearch(query => { query.set('platform', switched); return query; }, { replace: true });
  }

  async function send(text: string, images?: AttachedImage[], queue?: boolean, files?: File[]) {
    const next = target;
    if (!next) return composer.onSend?.(text, images, queue, files);
    setError('');
    setSending(true);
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
      const switched = (reason as { switched?: unknown } | null)?.switched;
      if (typeof switched === 'string' && switched && mounted.current) {
        // Adopting the platform remounts this composer; hand the retry to the next one.
        retries.set(sessionId, { platform: switched, error: message, attachments: attachments.current });
        adopt(next, switched);
      }
      if (message) setError(message);
      throw reason;
    } finally {
      setSending(false);
    }
  }

  return <>
    {error && <InlineAlert>{error}</InlineAlert>}
    {target && <InlineAlert compact tone="warning" retryLabel="Keep current platform" retrying={sending} onRetry={() => setTarget(null)}>
      {sending ? `Switching to ${nameOf(target.platform)}…` : composer.isRunning && !handoff?.interruptRestart
        ? `Sending queues a switch to ${nameOf(target.platform)} after this turn.` : `Sending switches this conversation to ${nameOf(target.platform)}.`}
    </InlineAlert>}
    {prompt && <Suspense fallback={null}>
      <SwitchConfirmDialog platformName={nameOf(prompt.platform)} confirmation={prompt.confirmation} onSettle={prompt.settle} />
    </Suspense>}
    <Composer {...composer} platform={platform} onSend={send} queueUnavailable={target && !handoff?.queueSwitch ? 'This platform cannot queue a switch.' : composer.queueUnavailable}
      initialAttachments={retry?.attachments ?? composer.initialAttachments}
      onAttachmentsChange={next => { attachments.current = next; composer.onAttachmentsChange?.(next); }}
      selectedModel={target ? target.model : composer.selectedModel}
      selectedAgent={target ? '' : composer.selectedAgent}
      selectedReasoning={target ? target.reasoning : composer.selectedReasoning}
      sessionPicker={{ owner, platform, directory, frozen: sending || !!composer.disabled, select: pick, error: setError }}
      onReasoningChange={level => {
        if (target) setTarget({ ...target, reasoning: level });
        else composer.onReasoningChange?.(level);
      }} />
  </>;
}
