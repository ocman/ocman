import type { QuestionItem } from './questions';

/** Unsubmitted answers to a question prompt, keyed by question index. */
export interface QuestionDraft {
  step: number;
  selectedIndices: Record<number, number | null>;
  multiSelected: Record<number, number[]>;
  customTexts: Record<number, string>;
  skipped: Record<number, boolean>;
}

// Per tab, like the pending question itself: survives leaving the session and reloading.
const KEY = 'ocman:questionDraft:';

// Answers are stored by index, so they only fit the exact questions they were given for.
const fingerprint = (questions: QuestionItem[]) =>
  JSON.stringify(questions.map(q => [q.question, !!q.multiple, q.options.map(o => o.label)]));

export function emptyQuestionDraft(): QuestionDraft {
  return { step: 0, selectedIndices: {}, multiSelected: {}, customTexts: {}, skipped: {} };
}

export function loadQuestionDraft(requestId: string, questions: QuestionItem[]): QuestionDraft {
  const empty = emptyQuestionDraft();
  try {
    const stored = JSON.parse(sessionStorage.getItem(KEY + requestId) || 'null');
    if (stored?.questions !== fingerprint(questions)) return empty;
    return { ...empty, ...stored.draft };
  } catch {
    return empty;
  }
}

export function saveQuestionDraft(requestId: string, questions: QuestionItem[], draft: QuestionDraft) {
  try {
    sessionStorage.setItem(KEY + requestId, JSON.stringify({ questions: fingerprint(questions), draft }));
  } catch {
    /* quota exceeded or unavailable: the answers last as long as the prompt is mounted */
  }
}

export function clearQuestionDraft(requestId: string) {
  try {
    sessionStorage.removeItem(KEY + requestId);
  } catch {
    /* unavailable */
  }
}
