import { useState, type ReactNode } from 'react';
import { useIsPrinting } from '../../lib/useIsPrinting';

export function ContextDisclosure({ label, className = '', children, expandForPrint = false }: {
  label: string;
  className?: string;
  children: ReactNode;
  expandForPrint?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const printing = useIsPrinting() && expandForPrint;
  const expanded = open || printing;
  return <details className={`oc-task-activity oc-task-details ${className}`} open={expanded}
    onToggle={(event) => { if (!printing) setOpen(event.currentTarget.open); }}>
    <summary>{label}</summary>
    {expanded && children}
  </details>;
}
