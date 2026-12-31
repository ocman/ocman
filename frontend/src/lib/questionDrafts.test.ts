// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearQuestionDraft, emptyQuestionDraft, loadQuestionDraft, saveQuestionDraft } from './questionDrafts';

const questions = [{ question: 'Which?', header: '1', options: [{ label: 'A', description: '' }] }];

describe('questionDrafts', () => {
  beforeEach(() => sessionStorage.clear());
  afterEach(() => vi.restoreAllMocks());

  it('starts empty when the stored value is corrupt', () => {
    sessionStorage.setItem('ocman:questionDraft:q', '{not json');
    expect(loadQuestionDraft('q', questions)).toEqual(emptyQuestionDraft());
  });

  it('does not throw when storage is unavailable', () => {
    const blocked = () => { throw new Error('blocked'); };
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked);
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(blocked);
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(blocked);
    saveQuestionDraft('q', questions, emptyQuestionDraft());
    clearQuestionDraft('q');
    expect(loadQuestionDraft('q', questions)).toEqual(emptyQuestionDraft());
  });
});
