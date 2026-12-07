import { describe, expect, it } from 'vitest';
import type { Message, Part, PartData } from './api';
import { createConvertMessages } from './convertMessages';

const instructions = 'Instructions from: /repo/.claude/worktrees/task/AGENTS.md\n# AGENTS.md\n\nProject instructions';
const message: Message = { id: 'user', sessionId: 's', timeCreated: 1, data: { role: 'user' } };

function part(id: string, data: PartData, serialized = false): Part {
  return { id, messageId: 'user', sessionId: 's', data: serialized ? JSON.stringify(data) : data };
}

describe('injected project instructions', () => {

  it('keeps a real prompt beside injected context', () => {
    const parts = [
      part('context', { type: 'text', text: instructions, synthetic: true }),
      part('prompt', { type: 'text', text: 'Fix the layout' }),
    ];
    expect(createConvertMessages()([message], parts)[0].content).toBe('Fix the layout');
  });

  it.each([
    { type: 'text', text: instructions, synthetic: false },
    { type: 'text', text: instructions },
    { type: 'text', text: '<shell state="completed">Finished</shell>', synthetic: true },
    { type: 'text', text: 'Please read AGENTS.md', synthetic: true },
    { type: 'text', text: 'Instructions from: /repo/notes.md\nNotes', synthetic: true },
    { type: 'text', text: 'Instructions from: /repo/AGENTS.md.backup\nNotes', synthetic: true },
    { type: 'text', text: 'Instructions from: /repo/AGENTS.md', synthetic: true },
  ] satisfies PartData[])('preserves other text: $text', (data) => {
    expect(createConvertMessages()([message], [part('text', data)])[0].content).toBe(data.text);
  });

});
