import { describe, it, expect } from 'vitest';
import { BUILTIN_COMMANDS, modelHasVariants } from './builtinCommands';
import type { SessionModelEntry } from '../api.types';

describe('BUILTIN_COMMANDS', () => {

  it('includes the /variants command (#300) for switching the model reasoning variant', () => {
    const variants = BUILTIN_COMMANDS.find((c) => c.name === 'variants');
    expect(variants).toBeDefined();
    expect(variants!.description).toMatch(/variant/i);
  });

});

describe('modelHasVariants (#300 — /variants gate)', () => {
  const entry = (over: Partial<SessionModelEntry>): SessionModelEntry => ({
    provider: 'anthropic',
    model: 'claude',
    ...over,
  });

  it('is true when the selected model exposes reasoning variants', () => {
    const entries = [entry({ provider: 'anthropic', model: 'claude', reasoning: ['low', 'high'] })];
    expect(modelHasVariants('anthropic/claude', entries)).toBe(true);
  });

});

