import type { ComponentPropsWithRef } from 'react';

type Props = ComponentPropsWithRef<'div'> & {
  active: boolean;
  flat?: boolean;
  archiving?: boolean;
};

export function SidebarRow({ active, flat, archiving, className = '', onKeyDown, ...props }: Props) {
  return <div {...props} role="button" tabIndex={0} aria-selected={active}
    className={`session-sidebar-item${active ? ' active' : ''}${archiving ? ' archiving' : ''}${flat ? ' flat' : ''} ${className}`}
    onKeyDown={(event) => {
      if (event.target !== event.currentTarget) return;
      if (onKeyDown) onKeyDown(event);
      else if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        event.currentTarget.click();
      }
    }} />;
}
