import * as RadixTooltip from '@radix-ui/react-tooltip';
import { useRef, type FC, type FocusEvent, type ReactElement, type ReactNode } from 'react';
import './Tooltip.css';

/** Default hover delay for tooltips. */
export const TOOLTIP_DELAY_MS = 300;

interface TooltipProps {
  content: ReactNode;
  children: ReactElement;
  delayDuration?: number;
  side?: RadixTooltip.TooltipContentProps['side'];
  contentClassName?: string;
  contentTestId?: string;
  arrow?: boolean;
  interactiveLabel?: string;
  open?: boolean;
  instantHover?: () => boolean;
  onTriggerPointerLeave?: () => void;
  onOpenChange?: (open: boolean) => void;
}

/**
 * Hover/focus tooltip. `children` must be a single element that accepts a
 * ref (it becomes the trigger via `asChild`).
 */
export const Tooltip: FC<TooltipProps> = ({
  content, children, delayDuration, side, contentClassName, contentTestId, arrow, open, instantHover,
  onTriggerPointerLeave, onOpenChange, interactiveLabel,
}) => {
  const handedOff = useRef(false);
  const triggerRef = useRef<HTMLElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const card = <RadixTooltip.Content
    className={contentClassName ? `oc-tooltip ${contentClassName}` : 'oc-tooltip'}
    data-testid={contentTestId}
    side={side} sideOffset={4}
    {...(interactiveLabel ? {
      role: 'group', 'aria-label': interactiveLabel, ref: contentRef,
      onBlur: (event: FocusEvent<HTMLDivElement>) => {
        if (!event.currentTarget.contains(event.relatedTarget) && !triggerRef.current?.contains(event.relatedTarget)) onOpenChange?.(false);
      },
      onEscapeKeyDown: () => {
        if (contentRef.current?.contains(document.activeElement)) triggerRef.current?.focus();
      },
    } : {})}
  >
    {content}
    {arrow && <RadixTooltip.Arrow className="oc-tooltip-arrow" />}
  </RadixTooltip.Content>;
  return <RadixTooltip.Provider delayDuration={delayDuration ?? TOOLTIP_DELAY_MS}
    skipDelayDuration={delayDuration === undefined ? undefined : 0}>
    <RadixTooltip.Root open={open} onOpenChange={onOpenChange}>
      <RadixTooltip.Trigger
        asChild
        ref={interactiveLabel ? node => { triggerRef.current = node; } : undefined}
        data-tooltip-trigger=""
        onBlur={(event) => {
          if (interactiveLabel && (contentRef.current?.contains(event.relatedTarget) ||
            (event.currentTarget.contains(event.relatedTarget) && contentRef.current?.querySelector('a[href]')))) {
            event.preventDefault();
          }
        }}
        onPointerLeave={(event) => {
          // A nested tooltip can cancel the dwell with a forwarded pointer move.
          // Only a real exit should rearm an instant handoff.
          if (event.type === 'pointerleave') {
            handedOff.current = false;
            if (event.pointerType !== 'touch') onTriggerPointerLeave?.();
          }
        }}
        onPointerMove={(event) => {
          if (event.pointerType === 'touch') return;
          // Radix normally remembers that the pointer already triggered this
          // hover. An instant handoff bypasses that bookkeeping.
          if (!handedOff.current && !instantHover?.()) return;
          event.preventDefault();
          if (!handedOff.current) {
            handedOff.current = true;
            onOpenChange?.(true);
          }
        }}
      >
        {children}
      </RadixTooltip.Trigger>
      {/* Keep interactive content next to the trigger in the tab order. */}
      {interactiveLabel ? card : <RadixTooltip.Portal>{card}</RadixTooltip.Portal>}
    </RadixTooltip.Root>
  </RadixTooltip.Provider>;
};
