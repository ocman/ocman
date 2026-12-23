import { useQuery } from '@tanstack/react-query';
import { create } from 'zustand';
import { fetchJSON, postJSON } from './api';
import type { PluginAction } from './plugins';
import { pluginCallResponseError } from './pluginCallError';
import { pollingQuery } from './resilientPolling';
import type { PluginIconDescriptor } from './pluginIcons';

/** A hub-local plugin that ships in-app UI (ui.v1), listed without running it. */
export interface PluginUI {
  pluginId: string;
  pluginLabel: string;
  ownerId: string;
  icon?: PluginIconDescriptor;
  navBadge?: boolean;
  /** The @ocman/plugin-ui range the bundle was built against. */
  sdk: string;
  hostSdk: string;
  compatible: boolean;
  index?: { url: string; sha256: string };
  actions: PluginAction['action'][];
}

export function usePluginUIs() {
  const query = useQuery({
    queryKey: ['plugin-uis'],
    ...pollingQuery((signal) => fetchJSON<PluginUI[]>('/api/plugins/ui', signal), 15_000),
    retry: false,
  });
  return { uis: query.data ?? [], loading: query.isPending, error: query.isError, refetch: () => query.refetch() };
}

export function callPluginUI<T>(pluginId: string, method: string, params: unknown, signal?: AbortSignal) {
  return postJSON<T>('/api/plugins/ui/call', { pluginId, method, ...(params === undefined ? {} : { params }) }, { signal, responseError: pluginCallResponseError });
}

/** The root query key of every ui.v1 call made by one plugin. */
export const pluginUIQueryKey = (pluginId: string) => ['plugin-ui-call', pluginId];

/** Header sub-titles set by mounted plugin interfaces, by plugin ID. */
export const usePluginTitles = create<{ titles: Record<string, string>; setTitle: (pluginId: string, title?: string) => void }>((set) => ({
  titles: {},
  setTitle: (pluginId, title) => set((state) => {
    const titles = { ...state.titles };
    if (title) titles[pluginId] = title; else delete titles[pluginId];
    return { titles };
  }),
}));

/** The header title for a plugin interface: its name, then the page it set. */
export function pluginHeaderTitle(label: string, title?: string) {
  return title && title !== label ? `${label} / ${title}` : label;
}
