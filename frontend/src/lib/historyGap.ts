/** Stored messages between two loaded parts, by time: from the first one that is missing up to the next loaded one. */
export interface HistoryGap { from: number; to: number }

/** Whether something that happened then belongs next to messages that are not loaded. */
export const inUnloadedHistory = (at: number, oldestStoredAt = -Infinity, gap?: HistoryGap) =>
  at < oldestStoredAt || !!gap && at >= gap.from && at < gap.to;
