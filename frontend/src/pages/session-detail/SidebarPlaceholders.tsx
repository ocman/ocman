import { LoadingState } from '../../components/LoadingState';
import { useUiStore } from '../../lib/uiStore';

// Shown while a sidebar's code loads. Each takes the sidebar's final width, so
// the conversation does not rewrap and move under the pointer when it arrives.

export function SessionSidebarPlaceholder() {
  const width = useUiStore((s) => s.sidebarWidth);
  return <div className="session-sidebar" style={{ width }}><LoadingState>Loading sessions…</LoadingState></div>;
}

export function RightPanelPlaceholder() {
  const width = useUiStore((s) => s.changesSidebarWidth);
  const collapsed = useUiStore((s) => s.changesSidebarOpenTabs.length === 0);
  // The panel's stylesheet loads with its code, so it may be missing here (hence
  // the inline size) or already apply its minimum width (hence the class). A
  // collapsed panel is only the 36px icon strip, too narrow for a label.
  return <aside className={`oc-changes-sidebar${collapsed ? ' collapsed' : ''}`} aria-label="Changes" aria-busy="true" style={{ width: collapsed ? 36 : width, flexShrink: 0 }}>
    {!collapsed && <div style={{ flex: 1 }}><LoadingState>Loading details…</LoadingState></div>}
  </aside>;
}
