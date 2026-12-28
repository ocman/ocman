import type { ReactNode, Ref } from 'react';
import type { AgentInfo, SessionInfo, SessionModelEntry, SlashCommand } from '../../lib/api';
import type { AttachedImage, AttachedFileRef } from './useComposerAttachments';
import type { SessionTarget, TargetWorktree } from './ComposerSelectorRow';
import type { TargetCandidate } from '../../lib/api.types';
import type { ModelPickerContext } from './ModelPicker';
import type { AsideDraft } from '../../lib/asides';

export interface ComposerHandle {
  /** Adds text at the end of a message draft and focuses it. Returns why it could not, or ''. */
  appendText?: (text: string) => string;
  openModelPicker: (query?: string) => void;
  openAgentPicker: (query?: string) => void;
  getText?: () => string;
}

export interface ComposerProps {
  /** Ctrl/Cmd+Enter holds the prompt for the next idle edge. */
  onSend?: (text: string, images?: AttachedImage[], queue?: boolean, files?: File[], sendId?: string) => void | Promise<void>;
  onRetryChange?: (delaySeconds: number | null) => void;
  /** Why Ctrl/Cmd+Enter cannot queue right now; set, it keeps the draft and shows this instead of sending. */
  queueUnavailable?: string;
  /** Asks a /btw side question. Absent where there is no conversation to ask about. */
  onAside?: (draft: AsideDraft) => Promise<unknown>;
  onCommand?: (command: string, args: string) => void | Promise<void>;
  /** Shell commands arrive with the leading ! removed. */
  onShell?: (command: string) => void | Promise<void>;
  shellExec?: boolean;
  queuedShellCommand?: string | null;
  onCancelQueuedShell?: () => void;
  queuedMessages?: { id: string; text: string; hasImages: boolean }[];
  onRemoveQueuedMessage?: (id: string) => void;
  onMoveQueuedMessage?: (id: string, direction: -1 | 1) => void;
  onAbort?: () => void;
  isRunning: boolean;
  /** The agent's predicted next prompt, offered while the message box is empty. */
  suggestedPrompt?: string;
  disabled?: boolean;
  disabledHint?: string;
  /** Short reason shown in the toolbar while disabled. */
  disabledLabel?: string;
  initialAttachments?: { images: AttachedImage[]; files: AttachedFileRef[]; pending?: number };
  /** With onAttachmentProcessing, owns the attachments; alone, observes the composer's own. */
  onAttachmentsChange?: (payload: { images: AttachedImage[]; files: AttachedFileRef[] }) => void;
  onAttachmentProcessing?: () => (batch: { images: AttachedImage[]; files: AttachedFileRef[] }) => void;
  models?: string[];
  modelEntries?: SessionModelEntry[];
  modelPicker?: ModelPickerContext;
  selectedModel?: string;
  onModelChange?: (model: string) => void;
  onToggleFavorite?: (provider: string, model: string, nextFavorite: boolean, platform?: string) => void;
  /** Refresh the session-scoped catalog whenever its picker opens. */
  onRefreshModels?: () => void;
  activeAgent?: string;
  selectedAgent?: string;
  onAgentChange?: (agent: string) => void;
  agents?: AgentInfo[];
  /** Accent colours remain muted until the authoritative catalog resolves. */
  agentsLoaded?: boolean;
  /** Platform slash commands when there is no session to fetch them for. */
  commands?: SlashCommand[];
  contextTokens?: number;
  contextLimit?: number;
  reportedCost?: SessionInfo['reportedCost'];
  activeDurationMs?: number;
  timeCreated?: number;
  durationMs?: number;
  sessionId?: string;
  /** Owning adapter for session-scoped uploads (compound id on remotes). */
  platform?: string;
  /** Draft storage key; defaults to sessionId. A new conversation has no session yet. */
  draftKey?: string;
  tokensPerSecond?: number;
  tokenStats?: {
    input: number;
    output: number;
    reasoning: number;
    cacheRead: number;
    cacheWrite: number;
    totalCost: number;
    contextWindow?: number;
  };
  estimatedCost?: number;
  sessionTreeStats?: {
    input: number;
    output: number;
    totalCost: number;
    totalEstCost: number;
    totalEffectiveCost: number;
    sessions: number;
  };
  selectedReasoning?: string;
  onReasoningChange?: (reasoning: string) => void;
  onLaunchRequest?: () => void;
  launching?: boolean;
  directory?: string;
  /** The session target can change only before its first message. */
  newConversation?: boolean;
  worktreesSupported?: boolean;
  worktrees?: TargetWorktree[];
  target?: SessionTarget;
  onTargetChange?: (target: SessionTarget) => void;
  permissionControl?: ReactNode;
  /** Fixed-size status shown before the session cost; must not change footer height. */
  footerStatus?: ReactNode;
  composerRef?: Ref<ComposerHandle>;
  sessionPicker?: {
    owner: string; platform: string; directory: string; frozen: boolean;
    select: (model: string, target?: string) => void;
    error: (message: string) => void;
  };
  remoteId?: string;
  remoteName?: string;
  remoteStale?: boolean;
  onMachineChange?: (target: TargetCandidate) => Promise<void>;
  machineSource?: { directory: string; remoteId: string };
}
