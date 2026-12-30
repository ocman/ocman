import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from 'react';
import { Button } from './Control';
import { Popover } from './Popover';
import { TOOLTIP_DELAY_MS } from './Tooltip';

/** A link-styled trigger whose popover opens on hover, or stays open after a click. Its content mounts when it opens. */
export function HoverPopover({ trigger, triggerLabel, label, className, popoverClassName, children }: {
  trigger: ReactNode; triggerLabel: string; label: string; className?: string; popoverClassName?: string;
  children: ReactNode;
}) {
  const button = useRef<HTMLButtonElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const id = useId();
  const [position, setPosition] = useState<CSSProperties | null>(null);
  // A click keeps the popover open after the pointer leaves.
  const [pinned, setPinned] = useState(false);
  const open = position !== null;

  const cancelTimer = () => clearTimeout(timer.current);
  const close = () => { cancelTimer(); setPosition(null); setPinned(false); };
  const show = () => {
    cancelTimer();
    const rect = button.current?.getBoundingClientRect();
    if (!rect) return;
    const left = Math.max(12, Math.min(rect.left, window.innerWidth - 352));
    const below = window.innerHeight - rect.bottom;
    // Open towards the side with more room, and scroll within it.
    setPosition(below >= rect.top
      ? { left, top: rect.bottom + 4, maxHeight: below - 16 }
      : { left, bottom: window.innerHeight - rect.top + 4, maxHeight: rect.top - 16 });
  };
  const enter = () => { cancelTimer(); if (!open) timer.current = setTimeout(show, TOOLTIP_DELAY_MS); };
  const leave = () => { cancelTimer(); if (!pinned) timer.current = setTimeout(close, 150); };
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!open) return;
    // The popover is fixed to the viewport, so it cannot follow a scrolling row.
    const onScroll = (event: Event) => {
      if (document.getElementById(id)?.contains(event.target as Node)) return;
      setPosition(null);
      setPinned(false);
    };
    document.addEventListener('scroll', onScroll, true);
    return () => document.removeEventListener('scroll', onScroll, true);
  }, [open, id]);

  return <>
    <Button ref={button} variant="link" size="small" className={className}
      aria-label={triggerLabel} aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined}
      onMouseEnter={enter} onMouseLeave={leave}
      onClick={() => { if (pinned) close(); else { show(); setPinned(true); } }}>
      {trigger}
    </Button>
    <Popover open={open} onClose={close} triggerRef={button} id={id} label={label} className={popoverClassName} style={position ?? undefined} autoFocus={pinned}>
      <div onMouseEnter={cancelTimer} onMouseLeave={leave}
        // Following a link inside the app leaves the popover's page or row behind.
        onClick={(event) => { if ((event.target as Element).closest('a:not([target])')) close(); }}>{children}</div>
    </Popover>
  </>;
}
