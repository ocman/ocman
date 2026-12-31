import { useRef, useState, type ReactNode } from 'react';
import type { AgentInfo } from '../../lib/api';
import { useClickOutside } from '../../lib/useClickOutside';
import { isMacPlatform } from '../../lib/shortcuts';
import { agentColor } from '../../lib/agentColor';
import { getContextWindow, formatTokenCount } from '../../lib/models/contextWindows';
import { formatCurrency, formatDate, formatDuration, formatTokensPerSecond } from '../../lib/format';
import { ModelLabel } from '../ModelLogo';
import { PlatformBadge } from '../PlatformBadge';
import { API_EQUIVALENT_TITLE } from '../ApiEquivalentCost';
import { Skeleton } from '../Skeleton';
import { Button } from '../Control';
import { TargetSelector } from './ComposerSelectorRow';
import type { SessionTarget, TargetWorktree } from './ComposerSelectorRow';
import { PhoneSettings } from './PhoneSettings';
import type { ComposerProps } from './composerTypes';

interface ComposerFooterProps extends Pick<ComposerProps, 'contextTokens' | 'contextLimit' | 'reportedCost'> {
  status?: ReactNode;
  /** Phones keep the new conversation's machine beside its checkout. */
  machineControl?: ReactNode;
  /** The toolbar's send button is already a stop button. */
  hideStop?: boolean;
  directory?: string;
  newConversation?: boolean;
  worktreesSupported?: boolean;
  worktrees?: TargetWorktree[];
  sessionId?: string;
  target?: SessionTarget;
  onTargetChange?: (target: SessionTarget) => void;
  disabled?: boolean;
  targetDisabled?: boolean;
  isRunning: boolean;
  effectiveAgent: string;
  agentsLoaded?: boolean;
  agents?: AgentInfo[];
  tokensPerSecond?: number;
  onAbort?: () => void;
  tokenStats?: {
    input: number;
    output: number;
    reasoning: number;
    cacheRead: number;
    cacheWrite: number;
    totalCost: number;
  };
  estimatedCost?: number;
  sessionTreeStats?: { input: number; output: number; totalCost: number; totalEstCost: number; totalEffectiveCost: number; sessions: number };
  effectiveModel: string;
  timeCreated?: number;
  durationMs?: number;
  visibleDurationMs: number;
}

export function ComposerFooter({
  status, machineControl, hideStop,
  directory, newConversation, worktreesSupported, worktrees, target, onTargetChange, targetDisabled, disabled, isRunning,
  effectiveAgent, agentsLoaded, agents, tokensPerSecond, onAbort, tokenStats,
  estimatedCost, sessionTreeStats, contextTokens, contextLimit, reportedCost, effectiveModel, timeCreated,
  durationMs, visibleDurationMs,
}: ComposerFooterProps) {
  const [showTokenPopover, setShowTokenPopover] = useState(false);
  const tokenPopoverRef = useRef<HTMLDivElement>(null);
  const contextWindow = contextLimit || getContextWindow(effectiveModel);
  const contextPercent = contextTokens != null && contextWindow
    ? Math.min(100, (contextTokens / contextWindow) * 100)
    : null;
  const contextTone = contextPercent == null ? ''
    : contextPercent > 40 ? ' oc-context-danger'
    : contextPercent > 20 ? ' oc-context-warn' : '';

  useClickOutside(tokenPopoverRef, showTokenPopover, () => setShowTokenPopover(false));
  const effectiveCost = sessionTreeStats?.totalEffectiveCost ?? tokenStats?.totalCost ?? 0;
  const billedCost = sessionTreeStats?.totalCost ?? tokenStats?.totalCost ?? 0;
  const reportedCostLabel = reportedCost
    ? `${new Intl.NumberFormat(undefined, { maximumFractionDigits: 6 }).format(reportedCost.amount)} ${reportedCost.currency}`
    : undefined;
  const hasTokenBreakdown = !!tokenStats && (tokenStats.input > 0 || tokenStats.output > 0
    || tokenStats.reasoning > 0 || tokenStats.cacheRead > 0 || tokenStats.cacheWrite > 0);
  const showContext = contextTokens != null && (contextTokens > 0 || !!contextLimit);

  return (
    <div className="oc-composer-footer">
      <span className="oc-composer-footer-left">
        {machineControl}
        {directory && newConversation && (
          <TargetSelector directory={directory} worktreesSupported={!!worktreesSupported} worktrees={worktrees} target={target} onTargetChange={onTargetChange} disabled={targetDisabled} />
        )}
        {!disabled && isRunning && (
          <>
            <span
              className="oc-bar-dots"
              data-testid="running-dots"
              style={effectiveAgent && agentsLoaded
                ? { '--oc-dot-color': agentColor(effectiveAgent, agents) } as Record<string, string>
                : undefined}
            >
              <span className="oc-thinking-dot" /><span className="oc-thinking-dot" /><span className="oc-thinking-dot" /><span className="oc-thinking-dot" /><span className="oc-thinking-dot" />
            </span>
            {tokensPerSecond != null && tokensPerSecond > 0 && (
              <span className="oc-tps-hint" title="Estimated output tokens per model-request second, excluding tool and approval waits. Based on completed messages; includes request startup latency.">{formatTokensPerSecond(tokensPerSecond)} tok/s</span>
            )}
            {!hideStop && <button type="button" className="oc-stop-btn" onClick={onAbort} title="Stop generation (Esc)">
              <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true">
                <rect x="1" y="1" width="8" height="8" rx="1.5" fill="currentColor" />
              </svg>
            </button>}
            <span className="oc-stop-hint">Esc to interrupt</span>
          </>
        )}
      </span>
      <span className="oc-composer-footer-right">
        {status}
        {tokenStats && (
          <span className="oc-context-usage-wrap" ref={tokenPopoverRef}>
            {(reportedCostLabel || effectiveCost > 0 || !showContext) && (
              <button type="button" className="oc-session-cost" title={reportedCostLabel || billedCost > 0 ? 'Click for cost and token usage details' : `${API_EQUIVALENT_TITLE}. Click for details`} onClick={() => setShowTokenPopover((value) => !value)}>
                {effectiveCost > 0 || !reportedCostLabel ? formatCurrency(effectiveCost, 2) : reportedCostLabel}
              </button>
            )}
            {showContext && (
              <button
                type="button"
                className={`oc-context-usage${contextTone}`}
                title="Click for token usage details"
                onClick={() => setShowTokenPopover((value) => !value)}
              >
                {formatTokenCount(contextTokens)}{contextPercent != null && ` (${contextPercent.toFixed(0)}%)`}
              </button>
            )}
            {showTokenPopover && (
              <div className="oc-token-popover">
                <div className="oc-token-popover-title">Session token usage</div>
                <div className="oc-token-popover-rows">
                  {hasTokenBreakdown && <>
                    <div className="oc-token-popover-row"><span className="oc-token-popover-label">Input</span><span className="oc-token-popover-value">{tokenStats.input.toLocaleString()}</span></div>
                    <div className="oc-token-popover-row"><span className="oc-token-popover-label">Output</span><span className="oc-token-popover-value">{tokenStats.output.toLocaleString()}</span></div>
                  </>}
                  {tokenStats.reasoning > 0 && <div className="oc-token-popover-row"><span className="oc-token-popover-label">Reasoning</span><span className="oc-token-popover-value">{tokenStats.reasoning.toLocaleString()}</span></div>}
                  {(tokenStats.cacheRead > 0 || tokenStats.cacheWrite > 0) && <div className="oc-token-popover-row"><span className="oc-token-popover-label">Cache read</span><span className="oc-token-popover-value">{tokenStats.cacheRead.toLocaleString()}</span></div>}
                  {tokenStats.cacheWrite > 0 && <div className="oc-token-popover-row"><span className="oc-token-popover-label">Cache write</span><span className="oc-token-popover-value">{tokenStats.cacheWrite.toLocaleString()}</span></div>}
                  {showContext && (
                    <>
                      {hasTokenBreakdown && <div className="oc-token-popover-divider" />}
                      <div className="oc-token-popover-row">
                        <span className="oc-token-popover-label">Context used</span>
                        <span className="oc-token-popover-value">{contextTokens.toLocaleString()}{contextWindow ? ` / ${contextWindow.toLocaleString()}` : ''}{contextPercent != null ? ` (${contextPercent.toFixed(0)}%)` : ''}</span>
                      </div>
                    </>
                  )}
                  {tokenStats.totalCost > 0 && <div className="oc-token-popover-row"><span className="oc-token-popover-label">Reported cost</span><span className="oc-token-popover-value">{`$${tokenStats.totalCost.toFixed(4)}`}</span></div>}
                  {reportedCostLabel && <div className="oc-token-popover-row"><span className="oc-token-popover-label">Active platform cost</span><span className="oc-token-popover-value">{reportedCostLabel}</span></div>}
                  <div className="oc-token-popover-divider" />
                  <div className="oc-token-popover-row oc-token-popover-cost">
                    <span className="oc-token-popover-label" title={API_EQUIVALENT_TITLE}>API-equivalent cost</span>
                    <span className="oc-token-popover-value">{estimatedCost != null ? `$${estimatedCost.toFixed(4)}` : 'n/a'}</span>
                  </div>
                  {timeCreated != null && (
                    <>
                      <div className="oc-token-popover-divider" />
                      <div className="oc-token-popover-subtitle">Timing</div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Started</span><span className="oc-token-popover-value">{formatDate(timeCreated)}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Total time</span><span className="oc-token-popover-value">{formatDuration(durationMs ?? 0)}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Agent time</span><span className="oc-token-popover-value">{formatDuration(visibleDurationMs)}</span></div>
                    </>
                  )}
                  {sessionTreeStats && sessionTreeStats.sessions > 1 && (
                    <>
                      <div className="oc-token-popover-divider" />
                      <div className="oc-token-popover-subtitle">Session + subagents ({sessionTreeStats.sessions})</div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Input</span><span className="oc-token-popover-value">{sessionTreeStats.input.toLocaleString()}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Output</span><span className="oc-token-popover-value">{sessionTreeStats.output.toLocaleString()}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Reported cost</span><span className="oc-token-popover-value">${sessionTreeStats.totalCost.toFixed(4)}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label" title={API_EQUIVALENT_TITLE}>API-equivalent cost</span><span className="oc-token-popover-value">${sessionTreeStats.totalEstCost.toFixed(4)}</span></div>
                      <div className="oc-token-popover-row"><span className="oc-token-popover-label">Cost</span><span className="oc-token-popover-value">${sessionTreeStats.totalEffectiveCost.toFixed(4)}</span></div>
                    </>
                  )}
                </div>
              </div>
            )}
          </span>
        )}
        {visibleDurationMs > 0 && <span className="oc-composer-duration" title="Total time spent answering">{formatDuration(visibleDurationMs)}</span>}
      </span>
    </div>
  );
}

interface ComposerToolbarProps {
  /** Collapse the settings into one button and a sheet. */
  isPhone?: boolean;
  machineName?: string;
  openReasoningPicker: () => void;
  machineControl?: ReactNode;
  platform?: string;
  agentSelection?: boolean;
  selectorsLoading?: boolean;
  isBashMode: boolean;
  /** The draft is a side question: say so and name the action. */
  aside?: { id: string; notice: string; action: string };
  uiDisabled: boolean;
  disabled?: boolean;
  disabledHint?: string;
  disabledLabel?: string;
  effectiveAgent: string;
  agentsLoaded?: boolean;
  agents?: AgentInfo[];
  openAgentPicker: () => void;
  hasModels: boolean;
  modelUnavailable: boolean;
  openModelPicker: () => void;
  modelButtonLabel: string;
  effectiveModel: string;
  hasReasoning: boolean;
  selectedReasoning?: string;
  permissionControl?: ReactNode;
  onLaunchRequest?: () => void;
  launching?: boolean;
  fileInputRef: React.RefObject<HTMLInputElement | null>;
  addFiles: (files: File[]) => void;
  isRunning: boolean;
  onAbort?: () => void;
  sending: boolean;
  hasContent: boolean;
  canQueue?: boolean;
  submit: (queue: boolean) => void;
}

export function ComposerToolbar({
  isBashMode, aside, uiDisabled, disabled, disabledHint, disabledLabel, effectiveAgent, agentsLoaded,
  agents, openAgentPicker, hasModels, modelUnavailable, openModelPicker,
  modelButtonLabel, effectiveModel, hasReasoning,
  selectedReasoning, permissionControl, onLaunchRequest, launching, fileInputRef,
  addFiles, machineControl, isPhone = false, machineName, openReasoningPicker,
  isRunning, onAbort, sending, hasContent, canQueue, submit, selectorsLoading, platform, agentSelection = true,
}: ComposerToolbarProps) {
  return (
    <div className="oc-composer-bar">
      <div className="oc-composer-bar-left">
        {!aside && machineControl}
        {!aside && platform && (!isPhone || isBashMode || selectorsLoading) && <PlatformBadge platform={platform} variant="icon" alwaysShow />}
        {aside ? (
          <span id={aside.id} role="status" className="oc-bar-aside"><i className="bi bi-eye-slash" aria-hidden="true" /> {aside.notice}</span>
        ) : isBashMode ? (
          <span className="oc-bar-shell">shell</span>
        ) : selectorsLoading ? (
          <span className="oc-composer-bar-left oc-bar-model" role="status" aria-label="Loading agents and models" aria-busy="true">
            {agentSelection && <Skeleton className="oc-skeleton-line" style={{ width: 56 }} />}
            <Skeleton className="oc-skeleton-line oc-bar-model" style={{ width: 144 }} />
            <Skeleton className="oc-skeleton-line" style={{ width: 48 }} />
          </span>
        ) : (
          <>
            {isPhone ? (
              <PhoneSettings platform={platform} machineName={machineName} disabled={uiDisabled}
                agentSelection={agentSelection} effectiveAgent={effectiveAgent} agentsLoaded={agentsLoaded} agents={agents} openAgentPicker={openAgentPicker}
                hasModels={hasModels} modelUnavailable={modelUnavailable} modelLabel={modelButtonLabel} effectiveModel={effectiveModel} openModelPicker={openModelPicker}
                hasReasoning={hasReasoning} selectedReasoning={selectedReasoning} openReasoningPicker={openReasoningPicker} permissionControl={permissionControl} />
            ) : <>
            {agentSelection && <button type="button" className="oc-bar-select" disabled={uiDisabled} onClick={openAgentPicker} title="Agent (click to change)">
              {effectiveAgent && agentsLoaded && <span className="oc-agent-swatch" aria-hidden="true" style={{ background: agentColor(effectiveAgent, agents) }} />}
              {effectiveAgent || 'Agent'}
            </button>}
            {hasModels && (
              <button
                type="button"
                className={`oc-bar-select oc-bar-model${modelUnavailable ? ' oc-bar-select--warn' : ''}`}
                disabled={uiDisabled}
                onClick={openModelPicker}
                title={modelUnavailable ? 'Provider is not connected on this session\'s machine. Connect it or choose another provider.' : 'Model (click to change)'}
              >
                {modelUnavailable && <i className="bi bi-exclamation-triangle-fill" aria-hidden="true" />}
                {modelButtonLabel ? <ModelLabel model={effectiveModel}><span className="oc-bar-model-name">{modelButtonLabel}</span></ModelLabel> : 'Model'}
              </button>
            )}
            {hasReasoning && (
              <button type="button" className="oc-bar-select oc-bar-reasoning" disabled={uiDisabled} onClick={openModelPicker} title={`Reasoning level (${isMacPlatform() ? '⌥' : 'Alt'}+R to cycle)`}>
                {selectedReasoning || 'default'}
              </button>
            )}
            {permissionControl}
            </>}
            {disabled && onLaunchRequest ? (
              <button type="button" className="oc-bar-launch" onClick={(event) => { event.stopPropagation(); onLaunchRequest(); }} disabled={launching} title={disabledHint || 'Launch the agent process'}>
                {launching ? 'Launching…' : 'Launch session'}
              </button>
            ) : disabled ? (
              <span className="oc-bar-hint" title={disabledHint || undefined}>{disabledLabel || 'No live connection'}</span>
            ) : null}
          </>
        )}
      </div>
      <div className="oc-composer-bar-right">
        {isRunning && hasContent && canQueue && !isBashMode && (
          <Button type="button" size="small" variant="ghost" className="oc-bar-queue" title="Queue for next idle" aria-label="Queue for next idle"
            disabled={uiDisabled} onClick={() => submit(true)}>
            <i className="bi bi-hourglass-split" aria-hidden="true" /><span className="oc-bar-queue-label"> Queue</span>
          </Button>
        )}
        {!aside && <button type="button" className="oc-bar-action" onClick={() => fileInputRef.current?.click()} disabled={uiDisabled} title="Attach file" aria-label="Attach file"><i className="bi bi-paperclip" aria-hidden="true" /></button>}
        <input ref={fileInputRef} type="file" multiple style={{ display: 'none' }} onChange={(event) => {
          addFiles(Array.from(event.target.files || []));
          event.target.value = '';
        }} />
        {aside ? (
          <Button type="button" size="small" className="oc-bar-ask" disabled={uiDisabled} aria-busy={sending} onClick={() => submit(false)}>
            <i className="bi bi-arrow-return-left" aria-hidden="true" /> {aside.action}
          </Button>
        ) : isRunning && !hasContent && !sending ? (
          <button type="button" className="oc-bar-send oc-bar-send-stop" onClick={onAbort} title="Stop generation (Esc)" aria-label="Stop generation">
            <svg width="12" height="12" viewBox="0 0 10 10" aria-hidden="true"><rect x="1" y="1" width="8" height="8" rx="1.5" fill="currentColor" /></svg>
          </button>
        ) : (
          <button
            type="button"
            className={`oc-bar-send${sending ? ' oc-bar-send-sending' : ''}`}
            data-perf="composer-send"
            disabled={uiDisabled}
            title={sending ? 'Sending message' : 'Send (Enter) · Queue for next idle (Ctrl+Enter)'}
            aria-label={sending ? 'Sending message' : 'Send message'}
            onClick={(event) => submit(event.ctrlKey || event.metaKey)}
          >
            {sending
              ? <span className="oc-spinner oc-bar-send-spinner" aria-hidden="true" />
              : <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 13V3M8 3L4 7M8 3l4 4" stroke="currentColor" strokeWidth="1.6" fill="none" strokeLinecap="round" strokeLinejoin="round" /></svg>}
          </button>
        )}
      </div>
    </div>
  );
}
