import { useQuery } from '@tanstack/react-query';
import { api } from './api';

// Server reads behind the Settings pages. Mutations stay plain api calls
// followed by a refetch/invalidate of the matching key.

export function useRemotes() {
  return useQuery({
    queryKey: ['remotes'],
    // Single-host instances answer with an empty list. A failure rejects, so
    // a failed refetch keeps the machines already shown.
    queryFn: ({ signal }) => api.listRemotes(signal),
  });
}

export function useRemoteAccess() {
  return useQuery({
    queryKey: ['remote-access'],
    queryFn: ({ signal }) => api.remoteAccess(signal),
  });
}

export function useWebhookRelaySettings() {
  return useQuery({
    queryKey: ['webhook-relay'],
    queryFn: ({ signal }) => api.getWebhookRelay(signal),
  });
}

export function useSharingSettings() {
  return useQuery({
    queryKey: ['sharing-settings'],
    queryFn: ({ signal }) => api.getSharingEnabled(signal),
  });
}

export function useHostCapabilities() {
  return useQuery({
    queryKey: ['capabilities', 'hosts'],
    queryFn: ({ signal }) => api.capabilities(signal),
    select: (data) => data.hosts ?? [],
    // Keep discovering owners even when all configured remotes are offline.
    // A disconnected owner disappears from hosts, stopping its plugin polls.
    refetchInterval: ({ state: { data } }) =>
      data && (data.hasEnabledRemotes !== undefined
        ? data.hasEnabledRemotes !== false
        : data.hosts?.some(host => host.remoteId !== 'local')) ? 10_000 : false,
  });
}
