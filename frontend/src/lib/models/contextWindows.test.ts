import { describe, it, expect } from 'vitest';
import {
  MODEL_CONTEXT_WINDOWS,
  getContextWindow,
  formatTokenCount,
} from './contextWindows';

describe('MODEL_CONTEXT_WINDOWS', () => {
  it('contains a few representative known models', () => {
    expect(MODEL_CONTEXT_WINDOWS['gpt-4o']).toBe(128_000);
    expect(MODEL_CONTEXT_WINDOWS['claude-opus-4']).toBe(200_000);
    expect(MODEL_CONTEXT_WINDOWS['gemini-1.5-pro']).toBe(2_097_152);
  });
});

describe('getContextWindow', () => {

  it('matches a provider-prefixed id via the suffix', () => {
    expect(getContextWindow('anthropic/claude-opus-4')).toBe(200_000);
    expect(getContextWindow('OpenAI/gpt-4o-mini')).toBe(128_000);
  });

  it('does not apply limits from a different model or variant', () => {
    expect(getContextWindow('claude-opus-4-FINETUNED')).toBeNull();
    expect(getContextWindow('anthropic/claude-opus-4-8')).toBeNull();
  });

  it('returns null for unknown models', () => {
    expect(getContextWindow('made-up-model')).toBeNull();
    expect(getContextWindow('constructor')).toBeNull();
  });
});

describe('formatTokenCount', () => {

  it('renders millions with one decimal place + M suffix', () => {
    expect(formatTokenCount(1_000_000)).toBe('1.0M');
    expect(formatTokenCount(1_234_567)).toBe('1.2M');
    expect(formatTokenCount(2_097_152)).toBe('2.1M');
  });
});
