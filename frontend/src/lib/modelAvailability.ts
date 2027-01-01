import type { SessionModelEntry } from './api';

/** Without the provider catalog nobody knows what is available; treat every
 *  entry as usable rather than flagging (and archiving) all of them. */
export const availabilityUnknown = (entries: SessionModelEntry[]) => entries.map((e) => ({ ...e, isAvailable: true }));

/** Another session's entries without its own picks, and without what another
 *  directory's configuration decides. The backend lends lists the same way. */
export const lentEntries = (entries: SessionModelEntry[], sameDirectory: boolean) => entries.map((e): SessionModelEntry => ({
  ...e, isSessionDefault: undefined, recentRank: undefined,
  ...(sameDirectory ? {} : { isProviderDefault: undefined, reasoning: undefined, isDefaultEligible: undefined, isAvailable: true }),
}));
