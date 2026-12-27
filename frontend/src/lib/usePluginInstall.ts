import { useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { pluginInstall, type PluginInstallStatus } from './pluginInstall';
import { readStorage, writeStorage } from './storage';

/**
 * Follows one installation attempt on a host until its result is acknowledged.
 * The attempt outlives the dialog, the Settings page and a reload, because a
 * build can take minutes and its result may need a review.
 */
export function usePluginInstall(owner: string) {
  const client = useQueryClient();
  const storageKey = `ocman-plugin-install:${owner}`;
  const [attempt, setAttempt] = useState(() => readStorage(storageKey) ?? '');
  const [lookupFailed, setLookupFailed] = useState(false);
  // Counts changes of the followed attempt, so a slow lookup cannot undo one.
  const generation = useRef(0);
  const query = useQuery({
    queryKey: ['plugin-install', owner, attempt],
    queryFn: ({ signal }) => pluginInstall.status(owner, attempt, signal),
    enabled: !!attempt,
    // A result is final, and a host that restarted since would only forget it.
    staleTime: ({ state }) => state.data && state.data.status !== 'running' ? Infinity : 1000,
    refetchInterval: ({ state }) => state.data && state.data.status !== 'running' ? false : state.error ? 5000 : 1000,
  });

  function follow(status: PluginInstallStatus) {
    generation.current += 1;
    setLookupFailed(false);
    client.setQueryData(['plugin-install', owner, status.id], status);
    writeStorage(storageKey, status.id);
    setAttempt(status.id);
  }
  function acknowledge() {
    generation.current += 1;
    writeStorage(storageKey, null);
    setAttempt('');
  }
  /** Picks up an installation another tab or browser started. */
  async function rejoin() {
    generation.current += 1;
    const current = generation.current;
    setLookupFailed(false);
    const status = await client.fetchQuery({
      queryKey: ['plugin-install', owner, ''], queryFn: () => pluginInstall.status(owner), staleTime: 0,
      retry: client.getDefaultOptions().queries?.retry,
    }).catch(() => null);
    if (generation.current !== current) return;
    if (!status) setLookupFailed(true);
    else if (status.status === 'running') follow(status);
  }
  const status = attempt ? query.data : undefined;
  return { attempt, status, finished: !!status && status.status !== 'running', failedRead: !!attempt && query.isError, retry: () => void query.refetch(), lookupFailed, follow, acknowledge, rejoin };
}

export type FollowedPluginInstall = ReturnType<typeof usePluginInstall>;
