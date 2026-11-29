import { useMemo } from 'react';
import type { Project, Session } from '../../lib/api';
import { useProjects } from '../../lib/queries';
import { shortPath } from '../../lib/format';
import { useProjectIdentityIndex } from '../../lib/useProjectIdentityIndex';
import { compareSidebarCompletion } from '../../lib/sidebarHelpers';
import type { SidebarProjectGroup } from './SessionSidebar';

export interface UseSidebarProjectGroupsOptions {
  enabled?: boolean;
  /** Project selected by a draft before it has a session. */
  activeProject?: { directory: string; remoteId?: string; draftId?: string };
  recentSessions: Session[];
}

export interface UseSidebarProjectGroupsResult {
  /** All known projects (unarchived + archived) from /api/projects. */
  allProjects: Project[] | undefined;
  sidebarProjectGroups: SidebarProjectGroup[];
}

/** Project membership for the sidebar filter, including projects without recent sessions. */
export function useSidebarProjectGroups({
  enabled = true,
  activeProject,
  recentSessions,
}: UseSidebarProjectGroupsOptions): UseSidebarProjectGroupsResult {
  const { data: allProjects } = useProjects({ enabled });
  const knownProjects = useMemo(() => allProjects ?? [], [allProjects]);
  const checkouts = useMemo(() => [...recentSessions, ...(activeProject ? [activeProject] : [])], [recentSessions, activeProject]);
  const identity = useProjectIdentityIndex(knownProjects, checkouts, enabled);

  const sidebarProjectGroups = useMemo<SidebarProjectGroup[]>(() => {
    const buckets = new Map<string, Session[]>();
    for (const s of recentSessions) {
      const key = identity(s.directory || '', s.remoteId).key;
      const existing = buckets.get(key);
      if (existing) existing.push(s);
      else buckets.set(key, [s]);
    }

    const groups: SidebarProjectGroup[] = Array.from(buckets.entries()).map(([key, sessions]) => {
      const sorted = [...sessions].sort(compareSidebarCompletion);
      const target = identity(sorted[0].directory || '', sorted[0].remoteId);
      const representative = sorted.find((s) => (s.remoteId || 'local') === (target.remoteId || 'local'));
      return {
        key,
        directory: target.directory,
        sessions: sorted,
        remoteId: target.remoteId || 'local',
        remoteName: target.remoteName ?? representative?.remoteName,
        platform: target.platform ?? representative?.platform,
      };
    });

    // List known unarchived projects even without recent sessions.
    for (const p of allProjects ?? []) {
      if (p.archived) continue;
      const target = identity(p.directory, p.remoteId);
      if (buckets.has(target.key)) continue;
      buckets.set(target.key, []);
      groups.push({
        key: target.key,
        directory: target.directory,
        sessions: [],
        remoteId: target.remoteId || 'local',
        remoteName: target.remoteName,
        platform: target.platform,
      });
    }
    return orderSidebarProjectGroups(groups);
  }, [recentSessions, allProjects, identity]);

  return { allProjects, sidebarProjectGroups };
}

export function orderSidebarProjectGroups(groups: SidebarProjectGroup[]) {
  return groups.sort((a, b) => shortPath(a.directory).localeCompare(shortPath(b.directory), undefined, { sensitivity: 'base' }));
}
