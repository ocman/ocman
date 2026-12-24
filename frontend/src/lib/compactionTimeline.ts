import type { ThreadMessageLike } from '@assistant-ui/react';
import type { SessionCompaction } from './api.types';

interface TimelineEntry { id: string; at: number; custom: Record<string, unknown> }

/** Display-only rows are added after conversion so they never enter chat stats or paging. */
export function interleave(messages: readonly ThreadMessageLike[], entries: readonly TimelineEntry[]): readonly ThreadMessageLike[] {
  if (!entries.length) return messages;
  let index = 0;
  const output: ThreadMessageLike[] = [];
  const emit = ({ id, at, custom }: TimelineEntry) => {
    output.push({ id, role: 'assistant', content: [], createdAt: new Date(at),
      status: { type: 'complete', reason: 'stop' }, metadata: { custom: { contextCompaction: true, ...custom } } });
  };
  for (const message of messages) {
    const at = message.createdAt?.getTime();
    while (at !== undefined && index < entries.length && entries[index]!.at < at) emit(entries[index++]!);
    output.push(message);
  }
  while (index < entries.length) emit(entries[index++]!);
  return output;
}

export function withCompactionTimeline(messages: readonly ThreadMessageLike[], entries?: readonly SessionCompaction[], oldestStoredAt = -Infinity): readonly ThreadMessageLike[] {
  return interleave(messages, (entries ?? []).filter((entry) => entry.at >= oldestStoredAt)
    .map((entry) => ({ id: `ocman:compaction:${entry.id}`, at: entry.at, custom: { acpCompaction: entry } })));
}
