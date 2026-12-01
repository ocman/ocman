import * as RadixTooltip from '@radix-ui/react-tooltip';
import type { FC, ReactElement, ReactNode } from 'react';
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
}

/**
 * Hover/focus tooltip. `children` must be a single element that accepts a
 * ref (it becomes the trigger via `asChild`).
 */
export const Tooltip: FC<TooltipProps> = ({
  content, children, delayDuration, side, contentClassName, contentTestId, arrow,
}) => (
  <RadixTooltip.Provider delayDuration={delayDuration ?? TOOLTIP_DELAY_MS}
    skipDelayDuration={delayDuration === undefined ? undefined : 0}>
    <RadixTooltip.Root>
      <RadixTooltip.Trigger asChild data-tooltip-trigger="">{children}</RadixTooltip.Trigger>
      <RadixTooltip.Portal>
        <RadixTooltip.Content
          className={contentClassName ? `oc-tooltip ${contentClassName}` : 'oc-tooltip'}
          data-testid={contentTestId}
          side={side} sideOffset={4}
        >
          {content}
          {arrow && <RadixTooltip.Arrow className="oc-tooltip-arrow" />}
        </RadixTooltip.Content>
      </RadixTooltip.Portal>
    </RadixTooltip.Root>
  </RadixTooltip.Provider>
);
