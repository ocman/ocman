import { describe, expect, it } from 'vitest';
import { explorationKind, messageExploration, type ExplorationMessage, type ExplorationPart } from './exploration';

const tool = (toolName: string, argsText = '', artifact?: unknown): ExplorationPart => ({
  type: 'tool-call', toolCallId: argsText, toolName, argsText, args: {}, artifact,
});
const message = (id: string, content: ExplorationMessage['content'], role: ExplorationMessage['role'] = 'assistant'): ExplorationMessage => ({
  id, role, content, metadata: { custom: {} },
});

describe('exploration classification', () => {
  it.each([
    ['read', '', 'file'], ['mcp_read', '', 'file'], ['Read', '', 'file'],
    ['grep', '', 'search'], ['mcp_Grep', '', 'search'], ['glob', '', 'search'],
    ['__read__', 'Read src/a.ts [limit=10]', 'file'],
    ['__read__', 'Grep something (*.go)', 'search'], ['__read__', 'Glob **/*.go', 'search'],
    ['__read__', 'Fetch https://example.com', null], ['webfetch', '', null], ['bash', '', null],
    ['__skill__', 'Skill "test"', null], ['__read__', 'unknown', null],
  ])('classifies %s %s as %s', (name, args, kind) => {
    expect(explorationKind(tool(name, args))).toBe(kind);
  });

  it('leaves text and tools with approval footnotes outside groups', () => {
    expect(explorationKind({ type: 'text', text: 'Read a file' })).toBeNull();
    expect(explorationKind(tool('read', 'file', { ocmanApprovals: [{}] }))).toBeNull();
  });

});

describe('adjacent exploration messages', () => {
  const a = message('a', [tool('__read__', 'Grep pattern')]);
  const c = message('c', [tool('__read__', 'Read b.go')]);

  it.each([
    message('break', [{ type: 'text', text: 'Now editing' }]),
    message('break', [tool('bash', 'completed\nls')]),
    message('break', [tool('__read__', 'Fetch https://example.com')]),
    message('break', [tool('__read__', 'Read user.txt')], 'user'),
    message('break', []),
  ])('does not cross $id boundaries', boundary => {
    expect(messageExploration([a, boundary, c], 'a')).toHaveLength(1);
    expect(messageExploration([a, boundary, c], 'c')).toHaveLength(1);
    expect(messageExploration([boundary], boundary.id)).toBeNull();
  });

});
