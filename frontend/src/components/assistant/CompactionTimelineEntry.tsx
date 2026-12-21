import { useState, type ReactNode } from 'react';
import type { SessionCompaction } from '../../lib/api.types';
import { useIsPrinting } from '../../lib/useIsPrinting';
import { ContextCompactionDivider } from './ConversationDivider';
import { MarkdownContent } from './MarkdownText';
import styles from './CompactionTimelineEntry.module.css';

export function CompactionSummary({ children, expandForPrint = false }: { children: ReactNode; expandForPrint?: boolean }) {
  const [open, setOpen] = useState(false);
  const printing = useIsPrinting() && expandForPrint;
  return <details className={styles.disclosure} open={open || printing}
    onToggle={(event) => { if (!printing) setOpen(event.currentTarget.open); }}>
    <summary>Compaction summary</summary>
    <div className="oc-msg-body oc-md">{children}</div>
  </details>;
}

function displayText(block: unknown): string {
  if (!block || typeof block !== 'object') return '';
  if ('type' in block && block.type === 'text' && 'text' in block && typeof block.text === 'string') return block.text;
  return '';
}

export function CompactionTimelineEntry({ entry }: { entry: SessionCompaction }) {
  const summary = entry.summary?.map(displayText).join('') ?? '';
  const status = entry.status === 'in_progress' ? 'In progress'
    : entry.status === 'failed' ? 'Failed' : entry.status === 'cancelled' ? 'Cancelled'
      : entry.status === 'completed' ? '' : 'Status unavailable';
  return <>
    <ContextCompactionDivider />
    {status && <p>{status}</p>}
    {entry.error && <p>{entry.error}</p>}
    {summary.trim() && <CompactionSummary><MarkdownContent text={summary} factoryCards={false} /></CompactionSummary>}
  </>;
}
