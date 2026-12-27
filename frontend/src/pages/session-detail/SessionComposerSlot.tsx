import type { ComponentProps } from 'react';
import { Composer } from '../../components/assistant/Composer';
import { PermissionPrompt } from '../../components/session/PermissionPrompt';
import { QuestionPrompt } from '../../components/session/QuestionPrompt';
import { ErrorBoundary } from '../../components/ErrorBoundary';
import { DraftHydrationGate } from '../../components/DraftHydrationGate';
import { FirstSubmissionNotice } from './FirstSubmissionNotice';
import { LaunchProgressCard } from '../../components/LaunchProgressCard';
import { useSessionFirstSubmission } from './firstSubmission';

import { SessionModelComposer } from './SessionModelComposer';

export interface SessionComposerSlotProps {
  sessionId: string;
  platformId: string;
  /** Session directory + owner; scope the launch progress card. */
  directory?: string;
  remoteId?: string;
  firstUnreadMessageId: string | null;
  onJumpToUnread: (messageId: string) => void;
  pendingPrompt?: boolean;
  childSession?: boolean;
  /** Applies a switching send's destination model and effort to the page. */
  onAdoptPlatform?: (platform: string, model: string, reasoning: string) => void;
  composer: ComponentProps<typeof Composer> | null;
}

export function SessionPromptSlot({ permission, question, questionHidden = false }: {
  permission: ComponentProps<typeof PermissionPrompt> | null;
  question: ComponentProps<typeof QuestionPrompt> | null;
  questionHidden?: boolean;
}) {
  const hideQuestion = questionHidden || Boolean(permission);
  return (
    <>
      {permission ? <PermissionPrompt {...permission} /> : null}
      {question ? (
        <div hidden={hideQuestion}>
          <QuestionPrompt key={question.question.requestId} {...question} hidden={hideQuestion} />
        </div>
      ) : null}
    </>
  );
}

/**
 * What sits below the thread: launch progress and composer.
 * Pending prompts render inside the conversation viewport.
 */
export function SessionComposerSlot({
  sessionId,
  platformId,
  directory,
  remoteId,
  childSession,
  onAdoptPlatform,
  pendingPrompt,
  composer,
}: SessionComposerSlotProps) {
  const firstPending = useSessionFirstSubmission(sessionId)?.pending;
  const switchable = !!directory && sessionId.startsWith('ocm_') && !childSession;
  const props = composer && { ...composer, platform: platformId,
    disabled: composer.disabled || pendingPrompt || firstPending,
    disabledHint: firstPending ? 'Waiting for the first submission…' : composer.disabledHint,
    onLaunchRequest: firstPending ? undefined : composer.onLaunchRequest };
  return (
    <ErrorBoundary name="session:composer" inline resetKey={sessionId}>
      {/* Keep the composer mounted so incoming prompts cannot destroy open dialogs. */}
      <LaunchProgressCard directory={directory} remoteId={remoteId} />
      {props ? (
        <DraftHydrationGate>
          <FirstSubmissionNotice sessionId={sessionId} />
          {/* Platform-keyed page boundaries still remount this; SessionModelComposer hands a failed switching send's retry to the next mount. */}
          {switchable ? <SessionModelComposer key={sessionId} sessionId={sessionId} platform={platformId}
            directory={directory} owner={remoteId || 'local'} composer={props} onAdoptPlatform={onAdoptPlatform} /> : <Composer {...props} />}
        </DraftHydrationGate>
      ) : null}
    </ErrorBoundary>
  );
}
