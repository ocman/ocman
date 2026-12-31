import { useCallback, useEffect, useRef, useState } from 'react';
import { loadQuestionDraft, saveQuestionDraft, type QuestionDraft } from '../../lib/questionDrafts';
import type { QuestionItem } from '../../lib/questions';

type Indices = QuestionDraft['selectedIndices'];
type Multi = QuestionDraft['multiSelected'];
type Texts = QuestionDraft['customTexts'];
type Skips = QuestionDraft['skipped'];

// Answer state for a question prompt: the current step, committed picks, typed
// answers and skipped optional questions, plus the rules that turn them into
// replies. Unsubmitted answers are kept so leaving the session does not lose
// them. Callers must remount per request id.
export function useQuestionAnswers(requestId: string, questions: QuestionItem[]) {
  const [initial] = useState(() => loadQuestionDraft(requestId, questions));
  const [currentStep, setCurrentStep] = useState(initial.step);
  // Single-select questions keep a single committed index (or null).
  const [selectedIndices, setSelectedIndices] = useState<Indices>(initial.selectedIndices);
  // Multi-select questions keep a set of committed indices.
  const [multiSelected, setMultiSelected] = useState<Multi>(initial.multiSelected);
  const [customTexts, setCustomTexts] = useState<Texts>(initial.customTexts);
  // Optional questions the user explicitly skipped; they answer with [].
  const [skipped, setSkipped] = useState<Skips>(initial.skipped);

  // Save changes only: a prompt nobody touched leaves nothing behind.
  const saved = useRef(JSON.stringify(initial));
  useEffect(() => {
    const draft: QuestionDraft = { step: currentStep, selectedIndices, multiSelected, customTexts, skipped };
    const next = JSON.stringify(draft);
    if (next === saved.current) return;
    saved.current = next;
    saveQuestionDraft(requestId, questions, draft);
  }, [requestId, questions, currentStep, selectedIndices, multiSelected, customTexts, skipped]);

  const isStepAnswered = useCallback((qi: number) => {
    const q = questions[qi];
    const custom = customTexts[qi]?.trim();
    if (skipped[qi]) return true;
    if (q?.multiple) {
      const sel = multiSelected[qi];
      return (Array.isArray(sel) && sel.length > 0) || !!custom;
    }
    const sel = selectedIndices[qi];
    return (sel != null && sel >= 0 && (!q || sel < q.options.length)) || !!custom;
  }, [selectedIndices, multiSelected, customTexts, skipped, questions]);

  // Compute the full answers array for given overrides of the selection maps,
  // so a handler can submit a fresh choice without waiting for a state flush.
  const computeAnswers = useCallback((indicesOverride?: Indices, multiOverride?: Multi, customOverride?: Texts): string[][] => {
    const indices = indicesOverride ?? selectedIndices;
    const multi = multiOverride ?? multiSelected;
    const customs = customOverride ?? customTexts;
    return questions.map((q, qi) => {
      const custom = customs[qi]?.trim();
      if (q.multiple) {
        const picks = (multi[qi] ?? [])
          .filter(oi => oi >= 0 && oi < q.options.length)
          .map(oi => q.options[oi].label);
        if (picks.length > 0) return picks;
        return custom ? [custom] : [];
      }
      const sel = indices[qi];
      if (sel != null && sel >= 0 && sel < q.options.length) return [q.options[sel].label];
      return custom ? [custom] : [];
    });
  }, [questions, selectedIndices, multiSelected, customTexts]);

  // Only skipped optional questions may have an empty answer.
  const isComplete = useCallback((answers: string[][], skips = skipped) =>
    answers.every((a, qi) => a.length > 0 || !!skips[qi]), [skipped]);

  // Toggle an option in a multi-select question; it supersedes typed text.
  const toggleOption = useCallback((qi: number, oi: number) => {
    setMultiSelected(prev => {
      const cur = prev[qi] ?? [];
      const next = cur.includes(oi) ? cur.filter(i => i !== oi) : [...cur, oi].sort((a, b) => a - b);
      return { ...prev, [qi]: next };
    });
    setCustomTexts(prev => (prev[qi] ? { ...prev, [qi]: '' } : prev));
  }, []);

  // Commit a single-select option and return the resulting indices.
  const chooseOption = useCallback((qi: number, oi: number): Indices => {
    const next = { ...selectedIndices, [qi]: oi };
    setSelectedIndices(next);
    setCustomTexts(prev => ({ ...prev, [qi]: '' }));
    return next;
  }, [selectedIndices]);

  // Drop any picks so the typed answer for qi is the one that counts.
  const clearPicks = useCallback((qi: number) => {
    setSelectedIndices(prev => ({ ...prev, [qi]: null }));
    setMultiSelected(prev => (prev[qi]?.length ? { ...prev, [qi]: [] } : prev));
  }, []);

  const setCustomText = useCallback((qi: number, text: string) => {
    setCustomTexts(prev => ({ ...prev, [qi]: text }));
  }, []);

  // Clear question qi's answer and mark it skipped. Returns the next maps so
  // the caller can submit without waiting for a state flush.
  const markSkipped = useCallback((qi: number) => {
    const next = {
      skipped: { ...skipped, [qi]: true },
      indices: { ...selectedIndices, [qi]: null },
      multi: { ...multiSelected, [qi]: [] },
      custom: { ...customTexts, [qi]: '' },
    };
    setSkipped(next.skipped);
    setSelectedIndices(next.indices);
    setMultiSelected(next.multi);
    setCustomTexts(next.custom);
    return next;
  }, [skipped, selectedIndices, multiSelected, customTexts]);

  return {
    currentStep, setCurrentStep,
    selectedIndices, multiSelected, customTexts,
    isStepAnswered, computeAnswers, isComplete,
    toggleOption, chooseOption, clearPicks, setCustomText, markSkipped,
  };
}
