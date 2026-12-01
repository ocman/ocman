import type { ComponentPropsWithRef } from 'react';

type Props = ComponentPropsWithRef<'div'> & {
  active: boolean;
  flat?: boolean;
  archiving?: boolean;
  ignoreNestedTooltipHover?: boolean;
  onRowPointerLeave?: () => void;
};

export function SidebarRow({ active, flat, archiving, className = '', onKeyDown,
  ignoreNestedTooltipHover, onPointerMove, onPointerLeave, onRowPointerLeave, ...props }: Props) {
  return <div {...props} role="button" tabIndex={0} aria-selected={active}
    className={`session-sidebar-item${active ? ' active' : ''}${archiving ? ' archiving' : ''}${flat ? ' flat' : ''} ${className}`}
    onPointerMove={ignoreNestedTooltipHover ? (event) => {
      const trigger = (event.target as Element).closest('[data-tooltip-trigger]');
      if (event.pointerType !== 'touch' && trigger && trigger !== event.currentTarget) {
        // Treat the nested tooltip trigger as outside the row's hover target.
        onPointerLeave?.(event);
        return;
      }
      onPointerMove?.(event);
    } : onPointerMove}
    onPointerLeave={onRowPointerLeave ? (event) => {
      onRowPointerLeave();
      onPointerLeave?.(event);
    } : onPointerLeave}
    onKeyDown={(event) => {
      if (event.target !== event.currentTarget) return;
      if (onKeyDown) onKeyDown(event);
      else if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        event.currentTarget.click();
      }
    }} />;
}
