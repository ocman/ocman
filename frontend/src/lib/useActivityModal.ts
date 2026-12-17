import { useLocation, useNavigate } from 'react-router-dom';

type ActivityState = {
  activityEntry?: true;
  phoneOverlay?: { name: string; value: string; scope: string };
};

function useActivityLocation() {
  const { pathname, search, hash, state: locationState } = useLocation();
  const navigate = useNavigate();
  const params = new URLSearchParams(search);
  const state = locationState as ActivityState | null;
  function write(next: URLSearchParams, replace: boolean, opened = false) {
    const query = next.size ? `?${next}` : '';
    const overlay = state?.phoneOverlay;
    // Keep the originating phone sidebar visible and focusable behind the dialog.
    const phoneOverlay = overlay?.scope === pathname + search + hash
      ? { ...overlay, scope: pathname + query + hash }
      : overlay;
    void navigate({ pathname, search: query, hash }, {
      replace, preventScrollReset: true,
      state: { ...state, phoneOverlay, ...(opened && { activityEntry: true }) },
    });
  }
  return { params, state, write, navigate };
}

export function useActivitySearchParams(inModal: boolean) {
  const { params, write } = useActivityLocation();
  return [params, (update: (previous: URLSearchParams) => URLSearchParams) => write(update(params), inModal)] as const;
}

export function useActivityModal() {
  const { params, state, write, navigate } = useActivityLocation();
  const tab = params.get('activity');
  const open = tab === 'tasks' || tab === 'resources';
  function setTab(value: string, machine?: string) {
    const next = new URLSearchParams(params);
    next.set('activity', value);
    if (machine !== undefined) {
      if (machine === 'local') next.delete('resourceMachine');
      else next.set('resourceMachine', machine);
      if (machine !== (params.get('resourceMachine') || 'local')) {
        for (const key of ['resourceProject', 'resourceSession', 'resourceProcess']) next.delete(key);
      }
    }
    write(next, open, !open);
  }
  function close() {
    if (state?.activityEntry) {
      void navigate(-1);
      return;
    }
    const next = new URLSearchParams(params);
    next.delete('activity');
    write(next, true);
  }
  return { tab, setTab, close };
}
