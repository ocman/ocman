import { describe, it, expect } from 'vitest';
import {
  MUTED_TOOL_NAMES,
  MUTED_LINE_TOOL_NAMES,
} from './mutedTools';

describe('MUTED_LINE_TOOL_NAMES', () => {
  it('is a strict superset of MUTED_TOOL_NAMES', () => {
    for (const name of MUTED_TOOL_NAMES) {
      expect(MUTED_LINE_TOOL_NAMES.has(name)).toBe(true);
    }
    expect(MUTED_LINE_TOOL_NAMES.size).toBe(MUTED_TOOL_NAMES.size + 1);
  });

});

