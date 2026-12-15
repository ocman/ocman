import { lazy, Suspense, useState, type ComponentProps } from 'react';
import { Composer } from '../../components/assistant/Composer';
import { PermissionPrompt } from '../../components/session/PermissionPrompt';
import { QuestionPrompt } from '../../components/session/QuestionPrompt';
import { ErrorBoundary } from '../../components/ErrorBoundary';
import { FirstSubmissionNotice } from './FirstSubmissionNotice';
import { LaunchProgressCard } from '../../components/LaunchProgressCard';
import { useSessionFirstSubmission } from './firstSubmission';

// Platform tabs need connection inventories and catalogs; load them when the
// picker is first requested, not on every cold conversation load.
const SessionModelComposer = lazy(() => import('./SessionModelComposer').then(m => ({ default: m.SessionModelComposer })));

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
          <QuestionPrompt {...question} hidden={hideQuestion} />
        </div>
      ) : null}
    </>
  );
}

/**
 * What sits below the thread: launch progress and composer.
 * Factory cards and pending prompts render inside the conversation viewport.
 */
export function SessionComposerSlot({
  sessionId,
  platformId,
  directory,
  remoteId,
  childSession,
  pendingPrompt,
  composer,
}: SessionComposerSlotProps) {
  const firstPending = useSessionFirstSubmission(sessionId)?.pending;
  const scope = `${sessionId}:${platformId}`;
  const [picker, setPicker] = useState<{ scope: string; query: string } | null>(null);
  const switchable = !!directory && sessionId.startsWith('ocm_') && !childSession && !firstPending;
  const plain = composer && <Composer {...composer} platform={platformId}
    disabled={composer.disabled || pendingPrompt || firstPending}
    disabledHint={firstPending ? 'Waiting for the first submission…' : composer.disabledHint}
    onLaunchRequest={firstPending ? undefined : composer.onLaunchRequest}
    onModelPickerRequest={switchable ? query => { setPicker({ scope, query }); return true; } : undefined} />;
  return (
    <ErrorBoundary name="session:composer" inline resetKey={sessionId}>
      {/* Keep the composer mounted so incoming prompts cannot destroy open dialogs. */}
      <LaunchProgressCard directory={directory} remoteId={remoteId} />
      {composer ? (
        <>
          <FirstSubmissionNotice sessionId={sessionId} />
          {switchable && picker?.scope === scope ? <Suspense fallback={plain}>
            <SessionModelComposer key={scope} sessionId={sessionId} platform={platformId} openPicker={picker.query}
              directory={directory} owner={remoteId || 'local'} composer={{ ...composer, disabled: composer.disabled || pendingPrompt }} />
          </Suspense> : plain}
        </>
      ) : null}
    </ErrorBoundary>
  );
}
