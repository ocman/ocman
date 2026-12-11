import { useSyncExternalStore } from 'react';
import type { InboxItem, InboxResponse } from './api';

interface DismissalEntry {
  status: 'pending' | 'settled';
  settledAt?: number;
}

interface InboxOptimisticSnapshot {
  dismissed: ReadonlyMap<string, DismissalEntry>;
  acknowledged: ReadonlySet<string>;
  errors: Readonly<Record<string, string>>;
}

export function inboxPermissionKey(permission: Pick<NonNullable<InboxItem['permission']>, 'platform' | 'sessionId' | 'permissionId'>): string {
  return `${permission.platform}:${permission.sessionId}:${permission.permissionId}`;
}

let snapshot: InboxOptimisticSnapshot = {
  dismissed: new Map(),
  acknowledged: new Set(),
  errors: {},
};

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

export function dismissInboxPermission(key: string): void {
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.set(key, { status: 'pending' });
  const nextErrors = { ...snapshot.errors };
  delete nextErrors[key];
  snapshot = { ...snapshot, dismissed: nextDismissed, errors: nextErrors };
  emit();
}

export function settleInboxPermission(key: string): void {
  const existing = snapshot.dismissed.get(key);
  if (!existing) return;
  const settledAt = Date.now();
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.set(key, { status: 'settled', settledAt });
  const nextAcknowledged = new Set(snapshot.acknowledged);
  nextAcknowledged.add(key);
  snapshot = { ...snapshot, dismissed: nextDismissed, acknowledged: nextAcknowledged };
  emit();
}

export function retireSettledInboxPermissions(fetchStartedAt: number, freshItems: InboxItem[]): void {
  const presentKeys = new Set<string>();
  for (const item of freshItems) {
    if (item.permission) presentKeys.add(inboxPermissionKey(item.permission));
  }

  let changed = false;
  const nextDismissed = new Map(snapshot.dismissed);
  const nextAcknowledged = new Set(snapshot.acknowledged);

  for (const [key, entry] of snapshot.dismissed) {
    if (entry.status === 'settled' && (entry.settledAt ?? 0) <= fetchStartedAt) {
      nextDismissed.delete(key);
      if (!presentKeys.has(key)) {
        nextAcknowledged.delete(key);
      }
      changed = true;
    }
  }
  for (const key of snapshot.acknowledged) {
    if (!nextDismissed.has(key) && !presentKeys.has(key)) {
      nextAcknowledged.delete(key);
      changed = true;
    }
  }

  if (!changed) return;
  snapshot = { ...snapshot, dismissed: nextDismissed, acknowledged: nextAcknowledged };
  emit();
}

export function failInboxPermission(key: string, message: string): void {
  const nextDismissed = new Map(snapshot.dismissed);
  nextDismissed.delete(key);
  const nextAcknowledged = new Set(snapshot.acknowledged);
  nextAcknowledged.delete(key);
  snapshot = {
    dismissed: nextDismissed,
    acknowledged: nextAcknowledged,
    errors: { ...snapshot.errors, [key]: message },
  };
  emit();
}

export function resetInboxOptimistic(): void {
  snapshot = { dismissed: new Map(), acknowledged: new Set(), errors: {} };
  emit();
}

export function useInboxOptimisticState(): InboxOptimisticSnapshot {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

export function useInboxPermissionState(permission: Pick<NonNullable<InboxItem['permission']>, 'platform' | 'sessionId' | 'permissionId'>): {
  acknowledged: boolean;
  error: string | null;
} {
  const { acknowledged, errors } = useInboxOptimisticState();
  const key = inboxPermissionKey(permission);
  return {
    acknowledged: acknowledged.has(key),
    error: errors[key] ?? null,
  };
}

export function filterDismissedInbox(
  data: InboxResponse,
  dismissed: ReadonlyMap<string, DismissalEntry>,
): InboxResponse {
  if (dismissed.size === 0) return data;
  let removed = 0;
  let removedUnread = 0;
  const items = data.items.filter((item) => {
    const key = item.permission ? inboxPermissionKey(item.permission) : null;
    if (key && dismissed.has(key)) {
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
