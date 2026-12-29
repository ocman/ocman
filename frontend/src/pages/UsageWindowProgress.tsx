import { useId } from 'react';

export function UsageWindowProgress({ label, usedPercent, elapsed, note }: { label: string; usedPercent: number; elapsed?: number; note?: string }) {
  const noteId = useId();
  const comparison = elapsed === usedPercent ? 'in line with' : usedPercent > (elapsed ?? 0) ? 'above' : 'below';
  const description = `${Math.round(elapsed ?? 0)}% of period elapsed. Usage is ${comparison} elapsed time.`;

  return (
    <>
      <div className="subscription-progress">
        <progress aria-label={label} aria-describedby={note ? noteId : undefined} max={100} value={usedPercent} />
        {elapsed !== undefined && <span
          className="subscription-progress-dot"
          role="img"
          aria-label={description}
          title={description}
          style={{ left: `${elapsed}%` }}
        />}
      </div>
      {note && <span id={noteId} className="subscription-usage-note">{note}</span>}
    </>
  );
}
