import { prChecksCacheKey } from './prChecksCache';
import { prWorkflowApi, type PRLink } from './prWorkflowApi';
import { usePRChecks } from './usePRChecks';

export function useLinkedPRChecks(link: PRLink, visible = true) {
  const sha = link.pr.headSha ?? '';
  return usePRChecks(
    prChecksCacheKey(link.remote.host, link.remote.repo, sha),
    `${link.platform}\0${link.sessionId}\0${link.remote.host}\0${link.remote.repo}\0${sha}`,
    visible && !!sha,
    (signal, refresh) => prWorkflowApi.checks(link, signal, refresh),
  );
}
