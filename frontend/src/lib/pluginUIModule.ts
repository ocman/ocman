import type { ComponentType } from 'react';

/**
 * Imports a plugin UI bundle from the host origin. Its bare imports were
 * rewritten at plugin build time to /plugin-shared/*.js, the host's own
 * module instances, so no import map (blocked by CSP) is needed.
 */
export async function importPluginModule(url: string): Promise<ComponentType> {
  const module = await import(/* @vite-ignore */ url) as { default?: unknown; Index?: unknown };
  const Index = module.default ?? module.Index;
  if (typeof Index !== 'function' && (typeof Index !== 'object' || Index === null)) {
    throw new Error('The plugin UI bundle exports no default or Index component.');
  }
  return Index as ComponentType;
}

/** The header popover a plugin bundle exports as `HeaderPopover`, or null when it exports none. */
export async function importPluginPopover(url: string): Promise<ComponentType<PluginPopoverProps> | null> {
  const module = await import(/* @vite-ignore */ url) as { HeaderPopover?: unknown };
  return typeof module.HeaderPopover === 'function' ? module.HeaderPopover as ComponentType<PluginPopoverProps> : null;
}

/** Props a plugin's `HeaderPopover` receives. `onClose` dismisses the popover. */
export interface PluginPopoverProps {
  noticeId: string;
  onClose(): void;
}
