import type { Check, CIState, PR } from './upstreamApi';

export interface PRBadgeInput {
  status: PR['status'];
  ci?: CIState;
  checks?: readonly Check[];
  // The first check result is still outstanding, so a green tone would be a guess.
  checksPending?: boolean;
}

/** What a PR badge shows, so text beside it can use the same color. */
export function prBadgeState({ status, ci, checks, checksPending = false }: PRBadgeInput, statusUnverified = false) {
  const active = status === 'open' || status === 'draft';
  // The forge rolls up to failure as soon as any check fails, even while others run.
  // A draft stays failed: a check that never reports back would keep it running forever.
  const state = ci === 'failure' && status !== 'draft' && checks?.some(check => check.state === 'pending') ? 'pending' : ci;
  const alert = active && (state === 'pending' || state === 'failure') ? state : undefined;
  // Only merged and closed are safe to color before the live state is known.
  const unsure = active && (checksPending || statusUnverified);
  return { active, state, alert, tone: unsure ? 'unverified' as const : alert ?? status };
}
