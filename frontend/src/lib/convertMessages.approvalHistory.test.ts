import { describe, expect, it } from 'vitest';
import type { Message, Part, PartData } from './api';
import { createConvertMessages } from './convertMessages';

const message = (id: string, role: Message['data']['role'], timeCreated: number): Message => ({
  id, sessionId: 'session', timeCreated, data: { role },
});
const part = (id: string, messageId: string, timeCreated: number, data: PartData): Part => ({
  id, messageId, sessionId: 'session', timeCreated, data,
});
const approval: PartData = {
  type: 'auto-approved', permission: 'edit', approvedBy: 'user',
  metadata: { tool: 'Write', file_path: '/repo/new.ts', content: 'hello' },
  patterns: ['/repo/new.ts'], askedAt: 150, approvedAt: 200,
};
const call = part('write-part', 'older', 100, {
  type: 'tool', tool: 'write', state: { status: 'completed', input: { file_path: '/repo/new.ts', content: 'hello' } },
});
const notice = part('approval-part', 'approval', 200, approval);

describe('approval locks after loading older history', () => {
  it('attaches an edit permission to its Write call when older history arrives', () => {
    const convert = createConvertMessages();
    const recent = message('recent', 'assistant', 300);
    expect(convert([recent], [])).toHaveLength(1);

    const messages = [message('older', 'assistant', 100), message('approval', 'notice', 200), recent];
    const result = convert(messages, [call, notice]);

    expect(result.map((m) => m.id)).toEqual(['older', 'recent']);
    expect(result[0].content).toEqual([expect.objectContaining({
      type: 'tool-call', toolName: 'write', artifact: expect.objectContaining({
        ocmanApprovals: [expect.objectContaining({ permission: 'edit', approvedBy: 'user' })],
      }),
    })]);
    expect(convert(messages, [call, notice])).toBe(result);
  });

  it('does not match an edit permission to an unrelated tool with identical input', () => {
    const result = createConvertMessages()(
      [message('older', 'assistant', 100), message('approval', 'notice', 200)],
      [part('read-part', 'older', 100, {
        type: 'tool', tool: 'read', state: { status: 'completed', input: { file_path: '/repo/new.ts', content: 'hello' } },
      }), notice],
    );
    expect(result.map((m) => m.id)).toEqual(['older', 'approval']);
  });

  // ACP approvals repeat the request, so their metadata never equals the input.
  it.each([
    ['bash', 'bash', { command: 'git status' }, { command: 'git status', cwd: '/repo' }, { command: "/bin/zsh -lc 'git status'" }],
    ['mcp__ocman__routines', 'mcp__ocman__routines', { action: 'list' },
      { server: 'ocman', tool: 'routines', arguments: { action: 'list' } }, { server: 'ocman', tool: 'routines', arguments: { action: 'list' } }],
  ])('attaches an ACP %s approval to the call it names', (permission, tool, input, metadata, rawInput) => {
    const toolCall = (id: string, start: number) => part(id, 'turn', start, {
      type: 'tool', tool, callID: id, state: { status: 'completed', input },
    });
    const result = createConvertMessages()(
      [message('turn', 'assistant', 100), message('approval', 'notice', 200)],
      // The named call is neither the latest match nor recorded before the request.
      [toolCall('other', 120), toolCall('named', 160), toolCall('later', 170), part('approval-part', 'approval', 200, {
        ...approval, permission, metadata: { acpToolCall: { toolCallId: 'named', rawInput }, ...metadata },
      })],
    );
    expect(result.map((m) => m.id)).toEqual(['turn']);
    const content = result[0].content as Exclude<typeof result[0]['content'], string>;
    const approved = content.filter((c) => c.type === 'tool-call' && c.artifact?.ocmanApprovals?.length);
    expect(approved).toEqual([expect.objectContaining({ toolCallId: 'named' })]);
  });
});
