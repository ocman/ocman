import { fetchJSON, queryString } from './api.requests';
import type { RepoFileContent, RepoFileList } from './api.types';

export function sessionSkillFiles(sessionId: string, platform: string, name: string, path: string | undefined, signal: AbortSignal) {
  return fetchJSON<{ list?: RepoFileList; file?: RepoFileContent }>(
    `/api/session/${encodeURIComponent(sessionId)}/skill-files${queryString({ platform, name, path })}`, signal,
  );
}
