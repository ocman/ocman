import { useCallback, useLayoutEffect, useRef, useState } from 'react';
import { markHandledByPrompt, numberKeyIndex, wasHandledByPrompt, type PromptKeyEvent as KeyEvent } from './promptKeyboard';
import type { QuestionItem } from '../../lib/questions';
import { useQuestionAnswers } from './useQuestionAnswers';
import './QuestionPrompt.css';

export interface PendingQuestion {
  requestId: string;
  sessionID: string;
  questions: QuestionItem[];
}

// Row index for the custom-answer input, always positioned after all options.
const CUSTOM_ROW = -1;

export function QuestionPrompt({
  question,
  onReply,
  onReject,
  disabled,
  hidden = false,
  error,
}: {
  question: PendingQuestion;
  onReply: (answers: string[][]) => void;
  onReject: () => void;
  disabled?: boolean;
  hidden?: boolean;
  error?: string | null;
}) {
  const {
    selectedIndices, multiSelected, customTexts,
    isStepAnswered, computeAnswers, isComplete,
    toggleOption: toggleAnswer, chooseOption, clearPicks, setCustomText, markSkipped,
  } = useQuestionAnswers(question.questions);
  const [currentStep, setCurrentStep] = useState(0);
  // Keyboard-focused row (option index or CUSTOM_ROW). Distinct from the
  // committed "selected" answer — focus moves freely with arrow keys,
  // selection only updates on Enter/number-key.
  const [focusedRow, setFocusedRow] = useState<number>(0);

  const wrapRef = useRef<HTMLDivElement>(null);
  const customInputRef = useRef<HTMLInputElement>(null);
  const handleKeyDownRef = useRef<((e: KeyEvent) => void) | null>(null);

  const totalSteps = question.questions.length;
  const isStepped = totalSteps > 1;
  const currentQ = question.questions[currentStep];
  const isMulti = !!currentQ?.multiple;
  // Free text is allowed unless the source explicitly disallows it.
  const allowCustom = currentQ?.custom !== false;

  const getAnswers = useCallback(() => computeAnswers(), [computeAnswers]);

  const goNext = useCallback(() => {
    if (currentStep < totalSteps - 1) setCurrentStep(s => s + 1);
  }, [currentStep, totalSteps]);

  const goPrev = useCallback(() => {
    if (currentStep > 0) setCurrentStep(s => s - 1);
  }, [currentStep]);

  const submit = useCallback(() => {
    if (disabled) return;
    const answers = getAnswers();
    if (isComplete(answers)) onReply(answers);
  }, [disabled, getAnswers, isComplete, onReply]);

  // Toggle an option in a multi-select question. Never auto-advances — the
  // user picks any number of options, then presses Next/Submit explicitly.
  const toggleOption = useCallback((qi: number, oi: number) => {
    if (!disabled) toggleAnswer(qi, oi);
  }, [disabled, toggleAnswer]);

  // Select an option, then auto-advance (or submit on the last step). Used by
  // click and keyboard selection on single-select questions — lets the user
  // answer an entire multi-step flow in N clicks without pressing Enter each
  // time. For multi-select questions this delegates to toggleOption (which
  // never auto-advances).
  const selectOption = useCallback((qi: number, oi: number) => {
    if (disabled) return;
    if (question.questions[qi]?.multiple) {
      toggleOption(qi, oi);
      return;
    }
    const nextIndices = chooseOption(qi, oi);

    // Auto-advance only when selecting on the current step (guards against
    // stale clicks during animations).
    if (qi !== currentStep) return;

    if (qi < totalSteps - 1) {
      setCurrentStep(qi + 1);
      return;
    }
    // Last step — submit if every question has an answer.
    const answers = computeAnswers(nextIndices);
    if (isComplete(answers)) onReply(answers);
  }, [disabled, question.questions, toggleOption, chooseOption, currentStep, totalSteps, computeAnswers, isComplete, onReply]);

  // Skip the current optional question: drop its answer, then advance or submit.
  const skip = useCallback(() => {
    if (disabled || !currentQ?.optional) return;
    const qi = currentStep;
    const next = markSkipped(qi);
    if (qi < totalSteps - 1) {
      setCurrentStep(qi + 1);
      return;
    }
    const answers = computeAnswers(next.indices, next.multi, next.custom);
    if (isComplete(answers, next.skipped)) onReply(answers);
  }, [disabled, currentQ, currentStep, markSkipped, totalSteps, computeAnswers, isComplete, onReply]);

  // Reset row focus & move DOM focus onto the wrapper whenever the visible
  // step changes (or on mount). Sync focusedRow to whatever's currently
  // selected so keyboard nav continues from the user's last choice.
  useLayoutEffect(() => {
    const q = question.questions[currentStep];
    const multi = q?.multiple ? multiSelected[currentStep] : undefined;
    const sel = selectedIndices[currentStep];
    // eslint-disable-next-line react-hooks/set-state-in-effect -- pre-paint layout effect paired with the DOM focus below; reads selection only on step change
    if (multi && multi.length > 0) setFocusedRow(multi[0]);
    else if (sel != null && sel >= 0) setFocusedRow(sel);
    else if (customTexts[currentStep]?.trim()) setFocusedRow(CUSTOM_ROW);
    else setFocusedRow(0);
    wrapRef.current?.focus();
    // Intentionally not depending on selectedIndices/customTexts — we only
    // want to re-sync when the user navigates to a new step.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentStep]);

  const moveFocus = useCallback((direction: 1 | -1) => {
    if (!currentQ) return;
    const rows: number[] = currentQ.options.map((_, i) => i);
    if (allowCustom) rows.push(CUSTOM_ROW);
    const currentIdx = rows.indexOf(focusedRow);
    const nextIdx = (currentIdx + direction + rows.length) % rows.length;
    const next = rows[nextIdx];
    setFocusedRow(next);
    if (next === CUSTOM_ROW) customInputRef.current?.focus();
    else {
      // Blur any focused input so the container handles keys again.
      if (document.activeElement instanceof HTMLElement &&
          document.activeElement !== wrapRef.current) {
        document.activeElement.blur();
      }
      wrapRef.current?.focus();
    }
  }, [allowCustom, currentQ, focusedRow]);

  const handleKeyDown = useCallback((e: KeyEvent) => {
    if (disabled || wasHandledByPrompt(e)) return;
    const target = e.target instanceof HTMLElement ? e.target : null;
    const isInputFocused = target?.tagName === 'INPUT';

    // Escape always dismisses, even from inside the text input.
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      onReject();
      return;
    }

    // Enter: commit the currently focused row and advance/submit.
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      if (isInputFocused) {
        // Typed custom answer — clear any previously selected option, then
        // advance/submit if the text is non-empty.
        if (customTexts[currentStep]?.trim()) {
          clearPicks(currentStep);
          if (currentStep < totalSteps - 1) goNext();
          else submit();
        }
        return;
      }
      if (!isMulti && focusedRow >= 0 && focusedRow < currentQ.options.length) {
        // Single-select: selectOption auto-advances or submits as appropriate.
        selectOption(currentStep, focusedRow);
        return;
      }
      // Multi-select (or nothing focused to commit) — Enter means "done
      // picking": advance/submit based on existing state.
      if (isStepped && currentStep < totalSteps - 1) {
        if (isStepAnswered(currentStep)) goNext();
      } else {
        submit();
      }
      return;
    }

    if (isInputFocused) return; // let the input handle everything else

    if (e.key === ' ') {
      e.preventDefault();
      return;
    }

    if (e.key === 'ArrowDown' || e.key === 'ArrowRight') {
      e.preventDefault();
      moveFocus(1);
      return;
    }
    if (e.key === 'ArrowUp' || e.key === 'ArrowLeft') {
      e.preventDefault();
      moveFocus(-1);
      return;
    }

    // Number keys 1-9 directly select the matching option.
    const idx = numberKeyIndex(e, currentQ.options.length);
    if (idx >= 0 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault();
      selectOption(currentStep, idx);
      setFocusedRow(idx);
      return;
    }

    // Unmodified only: Ctrl/Cmd+S is the browser's Save shortcut.
    if ((e.key === 's' || e.key === 'S') && currentQ.optional && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault();
      skip();
      return;
    }

    // Tab between steps
    if (isStepped) {
      if ((e.key === 'n' || e.key === 'N') && isStepAnswered(currentStep)) {
        e.preventDefault();
        goNext();
      } else if (e.key === 'p' || e.key === 'P') {
        e.preventDefault();
        goPrev();
      }
    }
  }, [currentQ.optional, currentQ.options.length, currentStep, disabled, goNext, goPrev, isStepAnswered, isStepped, isMulti, moveFocus, onReject, selectOption, skip, submit, totalSteps, focusedRow, customTexts, clearPicks]);

  // Keep a stable ref so the window listener always calls the latest version
  // of handleKeyDown, avoiding the "stale closure" problem when deps change
  // due to SSE updates racing with a keypress.
  useLayoutEffect(() => {
    handleKeyDownRef.current = handleKeyDown;
  });

  useLayoutEffect(() => {
    if (hidden) return;
    const onWindowKeyDown = (e: KeyboardEvent) => {
      if (wasHandledByPrompt(e)) return;
      handleKeyDownRef.current?.(e);
      markHandledByPrompt(e);
    };
    window.addEventListener('keydown', onWindowKeyDown, true);
    return () => window.removeEventListener('keydown', onWindowKeyDown, true);
  }, [hidden]);

  const allAnswered = isComplete(getAnswers());
  const isLastStep = currentStep === totalSteps - 1;

  return (
    <div
      ref={wrapRef}
      className="oc-question-wrap"
      tabIndex={-1}
      role="dialog"
      aria-label="Pending question"
      onKeyDown={handleKeyDown}
    >
      <div className="oc-question-box">
        {isStepped && (
          <div className="oc-question-step-indicator">
            {question.questions.map((_, si) => (
              <button
                key={si}
                type="button"
                className={`oc-question-step-dot${si === currentStep ? ' oc-question-step-active' : ''}${isStepAnswered(si) ? ' oc-question-step-done' : ''}`}
                onClick={() => setCurrentStep(si)}
                disabled={disabled}
                title={`Question ${si + 1}`}
                tabIndex={-1}
              />
            ))}
            <span className="oc-question-step-label">{currentStep + 1} / {totalSteps}</span>
          </div>
        )}
        <div className="oc-question-box-text">
          {currentQ.question}
          {isMulti && (
            <span className="oc-question-multi-hint"> (select all that apply)</span>
          )}
        </div>
        <div className="oc-question-box-options" role={isMulti ? 'group' : 'radiogroup'}>
          {currentQ.options.map((opt, oi) => {
            const selected = isMulti
              ? (multiSelected[currentStep]?.includes(oi) ?? false)
              : selectedIndices[currentStep] === oi;
            const focused = focusedRow === oi;
            return (
              <button
                key={oi}
                type="button"
                role={isMulti ? 'checkbox' : 'radio'}
                aria-checked={selected}
                className={`oc-question-opt-btn${selected ? ' oc-question-opt-selected' : ''}${focused ? ' oc-question-opt-focused' : ''}`}
                onClick={() => { selectOption(currentStep, oi); setFocusedRow(oi); }}
                onMouseEnter={() => setFocusedRow(oi)}
                disabled={disabled}
                tabIndex={-1}
              >
                <span className="oc-question-opt-num" aria-hidden="true">
                  {isMulti ? (selected ? '[x]' : '[ ]') : `${oi + 1}.`}
                </span>
                <span className="oc-question-opt-content">
                  <span className="oc-question-opt-label">{opt.label}</span>
                  {opt.description && (
                    <span className="oc-question-opt-desc">{opt.description}</span>
                  )}
                </span>
              </button>
            );
          })}
          {allowCustom && (
            <div
              className={`oc-question-opt-custom${customTexts[currentStep]?.trim() ? ' oc-question-opt-custom-active' : ''}${focusedRow === CUSTOM_ROW ? ' oc-question-opt-focused' : ''}`}
            >
              <span className="oc-question-opt-num" aria-hidden="true">
                {isMulti ? '[ ]' : `${currentQ.options.length + 1}.`}
              </span>
              <input
                ref={customInputRef}
                type="text"
                className="oc-question-inline-input"
                placeholder="Type your own answer"
                value={customTexts[currentStep] || ''}
                onChange={(e) => setCustomText(currentStep, e.target.value)}
                onFocus={() => {
                  setFocusedRow(CUSTOM_ROW);
                  clearPicks(currentStep);
                }}
                disabled={disabled}
              />
            </div>
          )}
        </div>
        <div className="oc-question-box-actions">
          {isStepped && currentStep > 0 && (
            <button
              type="button"
              className="oc-question-dismiss-btn"
              onClick={goPrev}
              disabled={disabled}
              tabIndex={-1}
            >Back</button>
          )}
          {isStepped && !isLastStep ? (
            <button
              type="button"
              className="oc-question-submit-btn"
              onClick={goNext}
              disabled={disabled || !isStepAnswered(currentStep)}
              tabIndex={-1}
            >Next</button>
          ) : (
            <button
              type="button"
              className="oc-question-submit-btn"
              onClick={submit}
              disabled={disabled || !allAnswered}
              tabIndex={-1}
            >Submit</button>
          )}
          {currentQ.optional && (
            <button
              type="button"
              className="oc-question-dismiss-btn"
              onClick={skip}
              disabled={disabled}
              tabIndex={-1}
            >Skip</button>
          )}
          <button
            type="button"
            className="oc-question-dismiss-btn"
            onClick={onReject}
            disabled={disabled}
            tabIndex={-1}
          >Dismiss</button>
          <span className="oc-question-keys">
            <kbd>↑↓</kbd> move &middot; <kbd>{isMulti ? 'space' : '1-9'}</kbd> {isMulti ? 'toggle' : 'pick'} &middot; <kbd>enter</kbd> {isStepped && !isLastStep ? 'next' : 'submit'}{currentQ.optional && <> &middot; <kbd>s</kbd> skip</>} &middot; <kbd>esc</kbd> dismiss
          </span>
        </div>
        {error && (
          <div className="oc-question-error">{error}</div>
        )}
      </div>
    </div>
  );
}
