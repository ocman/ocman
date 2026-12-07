import { create } from 'zustand';
import { queryEventRefresh } from './queryEventRefresh';
import { queryClient } from './queryClient';

export const localNavBadgeKey = ['plugin-nav-badges', 'local'];
export const useLiveNavBadges = create<{ ready: boolean }>(() => ({ ready: false }));
const refresh = queryEventRefresh(queryClient, localNavBadgeKey).schedule;
let lease: ReturnType<typeof setTimeout> | undefined;

// onopen alone isn't enough: older servers don't publish badge changes.
export function attachLiveNavBadges(source: EventSource) {
  let revision: string | undefined;
  source.addEventListener('b', (event) => {
    const next = (event as MessageEvent<string>).data;
    if (!/^\d+$/.test(next)) return;
    if (!useLiveNavBadges.getState().ready || next !== revision) {
      revision = next;
      useLiveNavBadges.setState({ ready: true });
      refresh();
    }
    clearTimeout(lease);
    lease = setTimeout(resetLiveNavBadges, 2_500);
  });
}

export function resetLiveNavBadges() {
  clearTimeout(lease);
  if (!useLiveNavBadges.getState().ready) return;
  useLiveNavBadges.setState({ ready: false });
  refresh();
}
