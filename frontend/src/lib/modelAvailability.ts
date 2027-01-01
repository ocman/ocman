import type { SessionModelEntry } from './api';

/** Without the provider catalog nobody knows what is available; treat every
 *  entry as usable rather than flagging (and archiving) all of them. */
export const availabilityUnknown = (entries: SessionModelEntry[]) => entries.map((e) => ({ ...e, isAvailable: true }));
