import { useSyncExternalStore } from 'react';
import type { InboxResponse } from './api';

const SETTLED_FALLBACK_MS = 15_000;

interface DismissalEntry {
  status: 'pending' | 'settled';
  settledAt?: number;
}

interface InboxOptimisticSnapshot {
  dismissed: ReadonlyMap<string, DismissalEntry>;
  errors: Readonly<Record<string, string>>;
}

let snapshot: InboxOptimisticSnapshot = {
  dismissed: new Map(),
  errors: {},
};

const fallbackTimers = new Map<string, ReturnType<typeof setTimeout>>();
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

function getSnapshot() {
  return snapshot;
}

function clearFallbackTimer(permissionId: string) {
  const timer = fallbackTimers.get(permissionId);
  if (timer !== undefined) {
    clearTimeout(timer);
    fallbackTimers.delete(permissionId);
  }
}

export function dismissInboxPermission(permissionId: string): void {
  clearFallbackTimer(permissionId);
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.set(permissionId, { status: 'pending' });
  const nextErrors = { ...snapshot.errors };
  delete nextErrors[permissionId];
  snapshot = { dismissed: nextDismissed, errors: nextErrors };
  emit();
}

export function settleInboxPermission(permissionId: string): void {
  const existing = snapshot.dismissed.get(permissionId);
  if (!existing) return;
  const settledAt = Date.now();
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.set(permissionId, { status: 'settled', settledAt });
  snapshot = { ...snapshot, dismissed: nextDismissed };
  emit();

  clearFallbackTimer(permissionId);
  fallbackTimers.set(permissionId, setTimeout(() => {
    fallbackTimers.delete(permissionId);
    const current = snapshot.dismissed.get(permissionId);
    if (current?.status === 'settled' && current.settledAt === settledAt) {
      const retired = new Map(snapshot.dismissed);
      retired.delete(permissionId);
      snapshot = { ...snapshot, dismissed: retired };
      emit();
    }
  }, SETTLED_FALLBACK_MS));
}

export function retireSettledInboxPermissions(fetchStartedAt: number): void {
  let changed = false;
  const nextDismissed = new Map(snapshot.dismissed);
  for (const [id, entry] of snapshot.dismissed) {
    if (entry.status === 'settled' && (entry.settledAt ?? 0) <= fetchStartedAt) {
      nextDismissed.delete(id);
      clearFallbackTimer(id);
      changed = true;
    }
  }
  if (!changed) return;
  snapshot = { ...snapshot, dismissed: nextDismissed };
  emit();
}

export function failInboxPermission(permissionId: string, message: string): void {
  clearFallbackTimer(permissionId);
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.delete(permissionId);
  snapshot = {
    dismissed: nextDismissed,
    errors: { ...snapshot.errors, [permissionId]: message },
  };
  emit();
}

export function resetInboxOptimistic(): void {
  for (const timer of fallbackTimers.values()) clearTimeout(timer);
  fallbackTimers.clear();
  snapshot = { dismissed: new Map(), errors: {} };
  emit();
}

export function useInboxOptimisticState(): InboxOptimisticSnapshot {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

export function useInboxPermissionError(permissionId: string): string | null {
  const { errors } = useInboxOptimisticState();
  return errors[permissionId] ?? null;
}

export function filterDismissedInbox(
  data: InboxResponse,
  dismissed: ReadonlyMap<string, DismissalEntry>,
): InboxResponse {
  if (dismissed.size === 0) return data;
  let removed = 0;
  let removedUnread = 0;
  const items = data.items.filter((item) => {
    const pid = item.permission?.permissionId;
    if (pid && dismissed.has(pid)) {
      removed++;
      if (!item.readAt) removedUnread++;
      return false;
    }
    return true;
  });
  if (removed === 0) return data;
  return {
    ...data,
    items,
    unreadTotal: Math.max(0, data.unreadTotal - removedUnread),
  };
}
