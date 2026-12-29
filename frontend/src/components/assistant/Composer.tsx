import { useState, useEffect, useLayoutEffect, useRef, useCallback, useMemo, useImperativeHandle, useId } from 'react';
import './Composer.css';
import { useComposerDrafts } from './useComposerDrafts';
import { clearDraft, getDraft, getDraftVersion, saveDraft, useDraftWriteError } from '../../lib/composerDraft';
import { useShortcut } from '../../lib/shortcutRegistry';
import { randomId } from '../../lib/randomId';
import { BackendUnavailableError, type SlashCommand } from '../../lib/api';
import { useComposerAttachments } from './useComposerAttachments';
import { useSlashMenu } from './useSlashMenu';
import { useComposerPickers } from './useComposerPickers';
import { useRunningDuration } from './useRunningDuration';
import { describeModel } from './composerModel';
import { agentColor } from '../../lib/agentColor';
import { ComposerFooter, ComposerToolbar } from './ComposerChrome';
import { lazyComponent } from '../lazyComponent';
import { SlashCommandMenu } from './SlashCommandMenu';
import { QueuedMessages } from './QueuedMessages';
import { routeComposerSubmit } from './composerSubmit';
import { KNOWN_AGENTS, modelHasVariants } from '../../lib/commands/builtinCommands';
import { ModalReturnFocusContext } from '../ModalReturnFocusContext';
import type { ComposerProps } from './composerTypes';
import { ComposerMachineSelector } from './ComposerMachineSelector';
import { HostBadge } from '../HostBadge';
import { usePlatformCapabilities } from '../../lib/useCapabilities';
import { isPromptBusy } from '../../lib/promptBusy';
import { Button } from '../Control';
import { InlineAlert } from '../InlineAlert';
import { asideName, parseAsideDraft, useAsidesContext, type AsideDraft } from '../../lib/asides';
import { asideNames, asideReferences, shareProblem } from '../../lib/asideShares';
import { SendRefusedError } from '../../lib/sendRefused';
import { LoadingState } from '../LoadingState';
import { useIsPhone } from '../../lib/useIsPhone';

export type { AttachedImage } from './useComposerAttachments';
export type { ComposerHandle } from './composerTypes';

const ComposerDialogs = lazyComponent(() => import('./ComposerDialogs').then(m => m.ComposerDialogs), 'Loading picker…', 'composer-picker');

// The React Compiler skips a component containing try/finally, or try/catch
// around conditional expressions, so these two live outside Composer.
/** Runs `action` and returns what it threw, staying synchronous when it is. */
function attempt(action: () => void | Promise<void>): Promise<{ error: unknown } | null> | { error: unknown } | null {
  try {
    return action()?.then(() => null, (error: unknown) => ({ error })) ?? null;
  } catch (error) {
    return { error };
  }
}

async function whilePending(setPending: (pending: boolean) => void, action: () => void | Promise<void>) {
  setPending(true);
  try {
    await action();
  } finally {
    setPending(false);
  }
}

export function Composer({
  onSend, onRetryChange, queueUnavailable, onAside, onCommand, onShell, shellExec, queuedShellCommand,
  onCancelQueuedShell, queuedMessages, onRemoveQueuedMessage, onMoveQueuedMessage,
  onAbort, isRunning, suggestedPrompt, disabled, models, modelEntries, modelPicker,
  selectedModel, onModelChange, onToggleFavorite, onRefreshModels, activeAgent,
  selectedAgent, onAgentChange, agents, agentsLoaded, commands, contextTokens, contextLimit, reportedCost,
  activeDurationMs, timeCreated, durationMs, sessionId, platform, draftKey: draftKeyProp, tokensPerSecond, initialAttachments, onAttachmentsChange, onAttachmentProcessing,
  tokenStats, estimatedCost, sessionTreeStats, selectedReasoning, onReasoningChange,
  disabledHint, disabledLabel, onLaunchRequest, launching, directory, newConversation,
  worktreesSupported, worktrees, permissionControl, footerStatus, composerRef, sessionPicker, target, onTargetChange,
  remoteId, remoteName, remoteStale, onMachineChange, machineSource,
}: ComposerProps) {
  const isPhone = useIsPhone();
  const wrapRef = useRef<HTMLDivElement>(null);
  const asideNoticeId = useId();
  const suggestionId = useId();
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [sending, setSending] = useState(false);
  const [sendNotice, setSendNotice] = useState<'busy' | 'queueFailed' | 'queueUnavailable' | null>(null);
  const [hasText, setHasText] = useState(false);
  const [asideDraft, setAsideDraft] = useState<AsideDraft | null>(null);
  const [asideError, setAsideError] = useState('');
  const [references, setReferences] = useState<number[]>([]);
  const { byNumber: knownAsides, refresh: refreshAsides } = useAsidesContext() ?? {};
  const [commandDraft, setCommandDraft] = useState(false);
  const [switchingMachine, setSwitchingMachine] = useState(false);
  const sendingRef = useRef(false);
  const mountedRef = useRef(true);
  const sessionIdRef = useRef(sessionId);
  // Drafts are keyed separately from the session: a new conversation keeps
  // one shared draft while it has no session to attach it to.
  const draftKey = draftKeyProp ?? sessionId;
  const draftWriteError = useDraftWriteError(draftKey);
  const draftKeyRef = useRef(draftKey);
  const inFlightRef = useRef<string | null>(null);
  const syncInputRef = useRef<(text: string) => void>(() => {});
  const { clearDraftNow, scheduleDraftSave, syncDraftNow } = useComposerDrafts(inputRef, draftKey, inFlightRef, (text) => syncInputRef.current(text));
  const visibleDurationMs = useRunningDuration(activeDurationMs, isRunning);
  const attachments = useComposerAttachments(sessionIdRef, disabled || sending || switchingMachine, platform, initialAttachments, onAttachmentProcessing, onAttachmentsChange);
  const { images, files } = attachments;

  useEffect(() => { sessionIdRef.current = sessionId; }, [sessionId]);
  useEffect(() => { draftKeyRef.current = draftKey; }, [draftKey]);
  useEffect(() => { sendingRef.current = sending; }, [sending]);
  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  // Restore focus after disabled controls commit, without stealing it from another control.
  const restoreFocusAfterSendRef = useRef(false);
  useEffect(() => {
    if (sending || !restoreFocusAfterSendRef.current) return;
    restoreFocusAfterSendRef.current = false;
    const el = inputRef.current;
    if (!el || el.disabled) return;
    const active = document.activeElement;
    if (active && active !== document.body) return;
    el.focus({ preventScroll: true });
  }, [sending]);

  useEffect(() => {
    const touchOnly = window.matchMedia?.('(any-pointer: coarse)').matches
      && !window.matchMedia?.('(any-pointer: fine)').matches;
    if (touchOnly) return;
    if (!disabled && inputRef.current) {
      const timer = setTimeout(() => {
        if (document.activeElement?.closest('[role="dialog"]')) return;
        if (document.activeElement?.tagName !== 'INPUT' && document.activeElement?.tagName !== 'TEXTAREA') {
          inputRef.current?.focus();
        }
      }, 0);
      return () => clearTimeout(timer);
    }
  }, [disabled]);

  const [isBashMode, setIsBashMode] = useState(false);
  const { revert, runtimeRestart, agentCatalog, asides } = usePlatformCapabilities(platform);
  const canAside = !!asides && !!onAside;
  const agentSelection = agentCatalog !== false;
  const hasModels = !!(sessionPicker || modelPicker || (models && models.length > 0) || (modelEntries && modelEntries.length > 0));
  const hasAgents = agentSelection && !!(agents && agents.length > 0);
  const cyclableAgents = hasAgents
    ? (agents || []).filter((a) => a.mode !== 'subagent' && !a.hidden).map((a) => a.name)
    : KNOWN_AGENTS;
  const agentOptions = agentSelection ? Array.from(new Set([activeAgent, ...cyclableAgents].filter((a): a is string => !!a))) : [];
  const effectiveAgent = agentSelection ? selectedAgent || activeAgent || '' : '';
  const hasVariants = modelHasVariants(selectedModel, modelEntries);
  const slash = useSlashMenu(sessionId, { hasModels, hasAgents, activeAgent: agentSelection ? activeAgent : undefined, hasVariants, revert, runtimeRestart, asides: canAside }, commands, platform);
  const pickers = useComposerPickers({
    inputRef, sessionIdRef: draftKeyRef, scheduleDraftSave, models, agents, agentOptions, agentSelection,
    onModelChange, onAgentChange, onRefreshModels,
    onTextChange: (text) => syncInputRef.current(text),
  });
  const { openAgentPicker, openSkillPicker, openRoutinePicker } = pickers;
  const openModelPicker = pickers.openModelPicker;
  const appendText = useCallback((text: string) => {
    const el = inputRef.current;
    if (!el || el.disabled) return 'The message box is not available right now.';
    if (el.value.trimStart().startsWith('/') || (!!shellExec && el.value.trimStart().startsWith('!'))) return 'Send or clear the command in the message box first.';
    el.value += (el.value && !/\s$/.test(el.value) ? ' ' : '') + text;
    syncInputRef.current(el.value);
    const key = draftKeyRef.current;
    if (key) scheduleDraftSave(key, () => el.value);
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    return '';
  }, [scheduleDraftSave, shellExec]);
  useImperativeHandle(composerRef, () => ({ openModelPicker, openAgentPicker, getText: () => inputRef.current?.value ?? '', appendText }), [openModelPicker, openAgentPicker, appendText]);

  const clearComposerInput = useCallback(() => {
    const el = inputRef.current;
    if (!el) return;
    el.value = '';
    syncInputRef.current('');
    slash.close();
    const key = draftKeyRef.current;
    if (key) clearDraftNow(key);
  }, [clearDraftNow, slash]);

  const selectSlashCommand = useCallback((cmd: SlashCommand) => {
    const el = inputRef.current;
    if (!el) return;
    if (cmd.name === 'model') { clearComposerInput(); openModelPicker(''); return; }
    if (cmd.name === 'agent' || cmd.name === 'agents') { clearComposerInput(); openAgentPicker(''); return; }
    if (cmd.name === 'help') { clearComposerInput(); pickers.help.setOpen(true); return; }
    if (cmd.name === 'skills') { clearComposerInput(); openSkillPicker(''); return; }
    if (cmd.name === 'routines') { clearComposerInput(); openRoutinePicker(''); return; }
    if (cmd.name === 'variants') { clearComposerInput(); pickers.reasoning.setOpen(true); return; }
    el.value = '/' + cmd.name + ' ';
    syncInputRef.current(el.value);
    el.focus();
    slash.close();
  }, [clearComposerInput, openModelPicker, openAgentPicker, openSkillPicker, openRoutinePicker, pickers, slash]);

  // Attachments are bound to the current target, so they block switching it.
  const selectorDisabled = sending || switchingMachine || attachments.pending > 0 || images.length > 0 || files.length > 0;
  const clearAfterSubmit = (submittedText?: string, submittedRevision?: number) => {
    const key = draftKeyRef.current;
    if (key) clearDraftNow(key, submittedText, submittedRevision);
    const remaining = key ? getDraft(key) : '';
    if (inputRef.current) inputRef.current.value = remaining;
    slash.close();
    syncInputRef.current(remaining);
    attachments.clear();
  };

  const runSubmit = async (execute: () => void | Promise<void>, queue?: boolean) => {
    if (disabled || sendingRef.current || attachments.pending > 0) return;
    const el = inputRef.current;
    if (!el) return;
    const hadFocus = document.activeElement === el;
    // The prompt is in flight, not a draft: drop it now so neither an unmount
    // nor a session switch mid-send parks it, and restore it only on failure.
    const key = draftKeyRef.current;
    const text = el.value;
    const draftVersion = key ? getDraftVersion(key) : 0;
    const previousDraft = key ? getDraft(key) : '';
    inFlightRef.current = text.trim();
    if (key) clearDraftNow(key, text, draftVersion);
    sendingRef.current = true;
    setSending(true);
    setSendNotice(null);
    setAsideError('');
    onRetryChange?.(null);
    const clearSubmitted = () => {
      // Re-pointed mid-send: the textarea now holds another session's draft.
      if (mountedRef.current && draftKeyRef.current === key) clearAfterSubmit(text, draftVersion);
      else {
        // A failed attempt may have restored the draft before a retry landed.
        if (key && getDraft(key) === text) clearDraft(key);
        if (mountedRef.current) attachments.clear();
      }
    };
    let retries = 0;
    let failure: unknown;
    while (mountedRef.current) {
      const outcome = attempt(() => {
        const submitted = execute();
        if (submitted) return submitted.then(clearSubmitted);
        clearSubmitted();
      });
      const failed = outcome instanceof Promise ? await outcome : outcome;
      if (!failed) break;
      const err = failed.error;
      if (key && text) saveDraft(key, text, draftVersion, previousDraft);
      if (mountedRef.current && key && draftKeyRef.current === key) syncDraftNow(key);
      // Back on the initiating key with an empty box: show the failed prompt again.
      if (mountedRef.current && draftKeyRef.current === key && !el.value.trim()) { el.value = text; syncInputRef.current(text); }
      if (queue === undefined || !(err instanceof BackendUnavailableError) || retries >= 5) {
        if (err instanceof SendRefusedError) {
          if (mountedRef.current && draftKeyRef.current === key) setAsideError(err.message);
        } else if (mountedRef.current && !newConversation && draftKeyRef.current === key && queue !== undefined)
          setSendNotice(queue ? 'queueFailed' : isPromptBusy(err) ? 'busy' : null);
        failure = err;
        break;
      }
      retries += 1;
      const delaySeconds = 2 ** (retries - 1);
      onRetryChange?.(delaySeconds);
      await new Promise(resolve => window.setTimeout(resolve, 1_000 * delaySeconds));
    }
    inFlightRef.current = null;
    if (mountedRef.current) {
      onRetryChange?.(null);
      sendingRef.current = false;
      restoreFocusAfterSendRef.current = hadFocus;
      setSending(false);
    }
    return failure;
  };

  const openClientCommand = (command: string, args: string) => {
    if (!['model', 'agent', 'agents', 'help', 'skills', 'routines', 'variants'].includes(command)) return false;
    clearComposerInput();
    setIsBashMode(false);
    setCommandDraft(false);
    if (command === 'model') openModelPicker(args);
    else if (command === 'agent' || command === 'agents') openAgentPicker(args);
    else if (command === 'help') pickers.help.setOpen(true);
    else if (command === 'skills') openSkillPicker(args);
    else if (command === 'variants') pickers.reasoning.setOpen(true);
    else openRoutinePicker(args);
    return true;
  };

  // A side question goes around sending and queueing: neither may see it.
  const submitAside = async (draft: AsideDraft, ask: NonNullable<typeof onAside>) => {
    if (!draft.question) { setAsideError('Enter a side question after /btw.'); return; }
    if (images.length > 0 || files.length > 0) { setAsideError('Side questions can\'t include attachments. Remove them first.'); return; }
    const key = draftKeyRef.current;
    const failure = await runSubmit(async () => { await ask(draft); });
    if (failure && mountedRef.current && draftKeyRef.current === key)
      setAsideError(failure instanceof Error && failure.message ? failure.message : 'Could not ask the side question.');
  };

  const submit = (queue: boolean) => {
    const raw = inputRef.current?.value ?? '';
    const aside = parseAsideDraft(raw);
    if (aside) {
      // Never fall through: unsupported or not, /btw must not reach the main agent.
      if (canAside && onAside) void submitAside(aside, onAside);
      else setAsideError(asides ? 'Start the conversation before asking a side question.' : 'Side questions are not available on this platform.');
      return;
    }
    const route = routeComposerSubmit(raw, { shellExec: !!shellExec });
    if (route.kind === 'noop' && images.length === 0 && files.length === 0) return;
    const withFileReferences = (text: string) => [text, attachments.fileReferenceText].filter(Boolean).join('\n\n');
    if (route.kind === 'command' && onCommand) {
      if (openClientCommand(route.command, route.args)) return;
      void runSubmit(() => onCommand(route.command, route.args));
    } else if (route.kind === 'shell' && onShell) {
      void runSubmit(() => onShell(route.command));
    } else if (queue && queueUnavailable) {
      setSendNotice('queueUnavailable');
    } else {
      const text = route.kind === 'send' ? route.text : route.kind === 'noop' ? '' : raw.trim();
      const numbers = asideReferences(text);
      const blocking = (asides: typeof knownAsides) => {
        const problem = asides && shareProblem(numbers, asides);
        return problem && !(queue && problem.waiting) ? problem.message : '';
      };
      const sendId = randomId();
      const send = () => onSend?.(withFileReferences(text), images.length > 0 ? images : undefined, queue,
        attachments.deferredFiles.length > 0 ? attachments.deferredFiles : undefined, sendId);
      void runSubmit(blocking(knownAsides) ? async () => {
        // This list can be behind. Read it again; if that fails, the server decides.
        const reason = blocking(await refreshAsides?.());
        if (reason) throw new SendRefusedError(reason);
        await send();
      } : send, queue);
    }
  };

  const suggestion = !disabled && !sending && !switchingMachine && !isRunning && !hasText && attachments.pending === 0
    && images.length === 0 && files.length === 0 && !queuedMessages?.length && !queuedShellCommand ? suggestedPrompt : undefined;
  // Fills the box without sending, so the prompt can still be edited.
  const acceptSuggestion = () => { if (suggestion) appendText(suggestion); };

  const handleInputKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (disabled || sendingRef.current) return;
    const el = e.currentTarget;
    const hasArg = el.value.includes(' ');
    const menuDown = e.key === 'ArrowDown' || (e.key === 'Tab' && !e.shiftKey);
    const menuUp = e.key === 'ArrowUp' || (e.key === 'Tab' && e.shiftKey);
    if (slash.open && !hasArg && (menuDown || menuUp)) {
      e.preventDefault(); slash.moveIndex(menuDown ? 1 : -1); return;
    }
    if (slash.open && e.key === 'Escape') { e.preventDefault(); slash.close(); return; }
    if (slash.open && !hasArg && e.key === 'Enter' && !e.shiftKey) {
      const cmd = slash.filtered[slash.index];
      if (cmd) { e.preventDefault(); selectSlashCommand(cmd); }
      // An unavailable /btw has no menu entry; submit says why.
      if (cmd || !parseAsideDraft(el.value)) return;
    }
    if (suggestion && !el.value && e.key === 'Tab' && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault(); acceptSuggestion(); return;
    }
    if (e.key === 'Tab' && !e.ctrlKey && !e.metaKey && !e.altKey && agentOptions.length > 0 && onAgentChange) {
      e.preventDefault();
      const index = agentOptions.indexOf(effectiveAgent);
      const direction = e.shiftKey ? -1 : 1;
      const nextIndex = index === -1
        ? (e.shiftKey ? agentOptions.length - 1 : 0)
        : (index + direction + agentOptions.length) % agentOptions.length;
      onAgentChange(agentOptions[nextIndex]);
      return;
    }
    if (e.key === 'c' && e.ctrlKey && el.value.trim() && el.selectionStart === el.selectionEnd) {
      e.preventDefault(); clearAfterSubmit(); return;
    }
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); submit(e.ctrlKey || e.metaKey); }
  };

  const syncInput = (text: string) => {
    setSendNotice(null);
    setAsideError('');
    setAsideDraft(parseAsideDraft(text));
    setReferences(previous => {
      const next = asideReferences(text);
      return next.join() === previous.join() ? previous : next;
    });
    setHasText(text.length > 0);
    setCommandDraft(text.trimStart().startsWith('/') || (!!shellExec && text.trimStart().startsWith('!')));
    setIsBashMode(text.startsWith('!') && !!shellExec);
    slash.syncToInput(text);
  };
  useLayoutEffect(() => { syncInputRef.current = syncInput; });
  useLayoutEffect(() => { syncInputRef.current(inputRef.current?.value ?? ''); }, [draftKey]);
  const handleInput = (e: React.FormEvent<HTMLTextAreaElement>) => {
    const el = e.currentTarget;
    syncInput(el.value);
    const key = draftKeyRef.current;
    if (key) scheduleDraftSave(key, () => el.value);
  };
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      if (e.key === 'Escape' && isRunning && onAbort) { e.preventDefault(); onAbort(); }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [isRunning, onAbort]);

  const effectiveModel = selectedModel || '';
  const { label: modelButtonLabel, unavailable: modelUnavailable, reasoningOptions } = describeModel(effectiveModel, modelEntries);
  const hasReasoning = reasoningOptions.length > 0;
  const reasoningCycleShortcut = useMemo(() => ({
    id: 'composer.reasoning-cycle', scope: 'composer' as const,
    description: 'Cycle reasoning level',
    enabled: () => !!(reasoningOptions.length > 0 && !disabled),
    handler: () => {
      if (reasoningOptions.length === 0 || !onReasoningChange) return;
      const cycle = ['', ...reasoningOptions];
      const cur = cycle.indexOf(selectedReasoning ?? '');
      onReasoningChange(cycle[(cur + 1) % cycle.length]);
    },
  }), [reasoningOptions, disabled, onReasoningChange, selectedReasoning]);
  useShortcut(reasoningCycleShortcut);

  const aside = canAside ? asideDraft : null;
  const sharing = !aside && !isBashMode && !!knownAsides && references.length > 0;
  const problem = sharing ? shareProblem(references, knownAsides) : null;
  const uiDisabled = disabled || sending || switchingMachine || attachments.pending > 0;
  const hasContent = hasText || images.length > 0 || files.length > 0 || attachments.pending > 0;
  const machineSelector = newConversation && directory && onMachineChange ? (
    <ComposerMachineSelector key={`${sessionId}:${directory}:${remoteId}`} directory={directory} source={machineSource} remoteId={remoteId}
      disabled={disabled || selectorDisabled} onSelect={(machine) => whilePending(setSwitchingMachine, () => onMachineChange(machine))} />
  ) : undefined;
  const shellQueueID = '__shell__';
  const queueItems = [...(queuedMessages || []), ...(queuedShellCommand ? [{
    id: shellQueueID, text: `!${queuedShellCommand}`, hasImages: false,
    canMove: false, removeLabel: 'Cancel queued shell command',
  }] : [])];

  return (
    <ModalReturnFocusContext value={inputRef}>
      <div className={`oc-composer-wrap${uiDisabled ? ' oc-composer-disabled' : ''}`} ref={wrapRef} data-perf="composer"
        onDragOver={attachments.handleDragOver} onDrop={attachments.handleDrop}
        onClick={disabled && onLaunchRequest ? onLaunchRequest : undefined}
        style={disabled && onLaunchRequest ? { cursor: 'pointer' } : undefined}>
        {draftWriteError && <InlineAlert compact>Draft not saved: {draftWriteError}. Your text is retained in this tab; editing retries the save.</InlineAlert>}
        {attachments.pending > 0 && <LoadingState className="oc-composer-attachment-status">Preparing attachments…</LoadingState>}
        {attachments.imageDropFailed && <InlineAlert compact>Could not attach the image from the browser. Save it first, then drop the saved file here.</InlineAlert>}
        {asideError && <InlineAlert compact>{asideError}</InlineAlert>}
        {sendNotice === 'busy' && <InlineAlert compact tone="warning" retryLabel="Queue message" retrying={uiDisabled} onRetry={() => submit(true)}>
          The agent is still working. Queue this message to send when it finishes.
        </InlineAlert>}
        {sendNotice === 'queueUnavailable' && queueUnavailable && <InlineAlert compact tone="warning">{queueUnavailable}</InlineAlert>}
        {sendNotice === 'queueFailed' && <InlineAlert compact>Could not confirm delivery. Check the conversation and queue before retrying.</InlineAlert>}
        {(pickers.model.open || pickers.agent.open || pickers.skill.open || pickers.routine.open || pickers.reasoning.open || pickers.help.open) && <ComposerDialogs pickers={pickers} models={models} modelEntries={modelEntries} modelPicker={modelPicker} sessionPicker={sessionPicker}
          effectiveModel={effectiveModel} onModelChange={onModelChange} onToggleFavorite={onToggleFavorite}
          agentOptions={agentOptions} agents={agents} activeAgent={activeAgent} effectiveAgent={effectiveAgent}
          onAgentChange={onAgentChange} commands={slash.commands} reasoningOptions={reasoningOptions}
          selectedReasoning={selectedReasoning} onReasoningChange={onReasoningChange} />}
        {slash.open && <SlashCommandMenu commands={slash.filtered} activeIndex={slash.index} menuRef={slash.menuRef}
          listboxId={slash.listboxId} optionId={slash.optionId} onSelect={selectSlashCommand} onHover={slash.setIndex} />}
        {!disabled && <QueuedMessages messages={queueItems}
          onRemove={(id) => id === shellQueueID ? onCancelQueuedShell?.() : onRemoveQueuedMessage?.(id)} onMove={onMoveQueuedMessage} />}
        <div className={`oc-composer${aside ? ' oc-composer-aside' : ''}`} style={aside ? undefined : isBashMode ? { borderLeftColor: '#f38ba8' }
          : !disabled && effectiveAgent && agentsLoaded ? { borderLeftColor: agentColor(effectiveAgent, agents) } : undefined}>
          {(images.length > 0 || files.length > 0) && <div className="oc-composer-images">
            {images.map((img, i) => <div key={i} className="oc-composer-image-thumb">
              <img src={img.url} alt={`Attachment ${i + 1}`} />
              <button type="button" className="oc-composer-image-remove" title={`Remove image attachment ${i + 1}`}
                aria-label={`Remove image attachment ${i + 1}`} onClick={() => attachments.removeImage(i)}>{'\u00D7'}</button>
            </div>)}
            {files.map((file, i) => <div key={`${file.path || file.name}:${i}`} className="oc-composer-file-thumb" title={file.path || file.name}>
              <span className="oc-composer-file-icon">file</span><span className="oc-composer-file-name">{file.name}</span>
              <button type="button" className="oc-composer-image-remove" title={`Remove attached file ${file.name}, attachment ${i + 1}`}
                aria-label={`Remove attached file ${file.name}, attachment ${i + 1}`} onClick={() => attachments.removeFile(i)}>{'\u00D7'}</button>
            </div>)}
          </div>}
          <textarea ref={inputRef} className="oc-composer-input" aria-label="Message" rows={1} disabled={uiDisabled}
            placeholder={disabled ? (disabledHint || 'No live connection to the agent') : suggestion ?? (isPhone ? 'Message' : undefined)}
            autoComplete="off" autoCorrect="off" autoCapitalize="off" spellCheck={false} {...slash.inputAria}
            aria-describedby={aside || sharing ? asideNoticeId : suggestion ? suggestionId : undefined}
            onBlur={slash.close} onKeyDown={handleInputKeyDown} onInput={handleInput} onPaste={attachments.handlePaste}
            data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other" />
          {suggestion && <Button id={suggestionId} variant="ghost" size="small" className="oc-composer-suggestion"
            aria-label={`Use suggested prompt: ${suggestion}`} title="Use suggested prompt (Tab)" onClick={acceptSuggestion}>Tab</Button>}
          {sharing && !asideError && <div id={asideNoticeId} role="status" className={`oc-composer-share${problem ? ' oc-composer-share-problem' : ''}`}>
            <i className={`bi bi-${problem ? 'exclamation-triangle' : 'eye'}`} aria-hidden="true" /> {problem?.message ?? `Shares ${asideNames(references)} with the main agent`}
          </div>}
          <ComposerToolbar platform={platform} isBashMode={isBashMode} aside={aside ? {
              id: asideNoticeId, action: aside.number === undefined ? 'Ask' : 'Reply',
              notice: aside.number === undefined ? 'Side question. The main agent won\'t see this' : `Replying to ${asideName(aside.number)}. The main agent won't see this`,
            } : undefined} uiDisabled={uiDisabled} disabled={disabled} disabledHint={disabledHint} disabledLabel={disabledLabel}
            isPhone={isPhone} machineName={!machineSelector && remoteId && remoteId !== 'local' ? `${remoteName || 'Remote'}${remoteStale ? ' (offline)' : ''}` : undefined}
            openReasoningPicker={() => { if (!uiDisabled) pickers.reasoning.setOpen(true); }}
            machineControl={isPhone ? undefined : machineSelector ?? <HostBadge showIcon alwaysShow={!!remoteId && remoteId !== 'local'}
              remoteId={remoteId} remoteName={remoteName} stale={remoteStale} />}
            effectiveAgent={effectiveAgent} agentsLoaded={agentsLoaded} agents={agents} agentSelection={agentSelection}
            selectorsLoading={newConversation && !agentsLoaded && !modelPicker?.tabs}
            openAgentPicker={() => { if (!uiDisabled) openAgentPicker(); }} hasModels={hasModels} modelUnavailable={modelUnavailable}
            openModelPicker={() => { if (!uiDisabled) openModelPicker(); }} modelButtonLabel={modelButtonLabel} effectiveModel={effectiveModel}
            hasReasoning={hasReasoning}
            selectedReasoning={selectedReasoning} permissionControl={permissionControl} onLaunchRequest={onLaunchRequest}
            launching={launching} fileInputRef={fileInputRef} addFiles={(selectedFiles) => { void attachments.addFiles(selectedFiles); }}
            canQueue={!!onSend && !commandDraft}
            isRunning={isRunning} hasContent={hasContent} onAbort={onAbort} sending={sending} submit={submit} />
        </div>
        <ComposerFooter directory={directory} newConversation={newConversation} worktreesSupported={worktreesSupported} worktrees={worktrees}
          status={footerStatus} machineControl={isPhone ? machineSelector : undefined} hideStop={isPhone && !hasContent && !sending}
          sessionId={sessionId} disabled={disabled} targetDisabled={uiDisabled} target={target} onTargetChange={onTargetChange} isRunning={isRunning} effectiveAgent={effectiveAgent} agentsLoaded={agentsLoaded}
          agents={agents} tokensPerSecond={tokensPerSecond} onAbort={onAbort} tokenStats={tokenStats} estimatedCost={estimatedCost}
          sessionTreeStats={sessionTreeStats} contextTokens={contextTokens} contextLimit={contextLimit}
          reportedCost={reportedCost} effectiveModel={effectiveModel}
          timeCreated={timeCreated} durationMs={durationMs} visibleDurationMs={visibleDurationMs} />
      </div>
    </ModalReturnFocusContext>
  );
}
