import type { SessionModelEntry } from './api';

/** Without the provider catalog nobody knows what is available; treat every
 *  entry as usable rather than flagging (and archiving) all of them. */
export const availabilityUnknown = (entries: SessionModelEntry[]) => entries.map((e) => ({ ...e, isAvailable: true }));

/** Entries read for another session or directory: without that session's own
 *  picks, and without what that directory's configuration decides. The backend
 *  lends lists the same way. */
export const lentEntries = (entries: SessionModelEntry[], sameSession: boolean, sameDirectory: boolean) => entries.map((e): SessionModelEntry => ({
  ...e,
  ...(sameSession ? {} : { isSessionDefault: undefined, recentRank: undefined }),
  ...(sameDirectory ? {} : { isProviderDefault: undefined, reasoning: undefined, isDefaultEligible: undefined, isAvailable: true }),
}));
