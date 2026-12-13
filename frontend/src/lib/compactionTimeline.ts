import type { ThreadMessageLike } from '@assistant-ui/react';
import type { SessionCompaction } from './api.types';

/** Display-only rows are added after conversion so they never enter chat stats or paging. */
export function withCompactionTimeline(messages: readonly ThreadMessageLike[], entries?: readonly SessionCompaction[], oldestStoredAt = -Infinity): readonly ThreadMessageLike[] {
  if (!entries?.length) return messages;
  const pending = entries.filter((entry) => entry.at >= oldestStoredAt);
  if (!pending.length) return messages;
  let index = 0;
  const output: ThreadMessageLike[] = [];
  const emit = (entry: SessionCompaction) => {
    output.push({ id: `ocman:compaction:${entry.id}`, role: 'assistant', content: [], createdAt: new Date(entry.at),
      status: { type: 'complete', reason: 'stop' }, metadata: { custom: { contextCompaction: true, acpCompaction: entry } } });
  };
  for (const message of messages) {
    const at = message.createdAt?.getTime();
    while (at !== undefined && index < pending.length && pending[index]!.at < at) emit(pending[index++]!);
    output.push(message);
  }
  while (index < pending.length) emit(pending[index++]!);
  return output;
}
