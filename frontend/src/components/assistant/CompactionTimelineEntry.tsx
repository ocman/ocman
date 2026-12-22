import type { ReactNode } from 'react';
import type { SessionCompaction } from '../../lib/api.types';
import { ContextDisclosure } from './ContextDisclosure';
import { MarkdownContent } from './MarkdownText';
import { FeedbackBlock } from './TaskNotification';

export function CompactionBlock({ children, status }: { children?: ReactNode; status?: string }) {
  return <FeedbackBlock label="Context compaction" title="Context compaction" status={status}>{children}</FeedbackBlock>;
}

export function CompactionSummary({ children, expandForPrint = false }: { children: ReactNode; expandForPrint?: boolean }) {
  return <ContextDisclosure label="Compaction summary" expandForPrint={expandForPrint}>
    <div className="oc-msg-body oc-md">{children}</div>
  </ContextDisclosure>;
}

function displayText(block: unknown): string {
  if (!block || typeof block !== 'object') return '';
  if ('type' in block && block.type === 'text' && 'text' in block && typeof block.text === 'string') return block.text;
  return '';
}

export function CompactionTimelineEntry({ entry }: { entry: SessionCompaction }) {
  const summary = entry.summary?.map(displayText).join('') ?? '';
  const status = entry.status === 'in_progress' ? 'in progress'
    : entry.status === 'failed' || entry.status === 'cancelled' ? entry.status
      : entry.status === 'completed' ? '' : 'status unavailable';
  return <CompactionBlock status={status}>
    {entry.error && <p className="oc-task-result oc-task-result-expanded">{entry.error}</p>}
    {summary.trim() && <CompactionSummary><MarkdownContent text={summary} factoryCards={false} /></CompactionSummary>}
  </CompactionBlock>;
}
