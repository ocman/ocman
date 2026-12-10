import { useSyncExternalStore } from 'react';
import type { InboxResponse } from './api';

interface InboxOptimisticSnapshot {
  dismissedIds: ReadonlySet<string>;
  errors: Readonly<Record<string, string>>;
}

let snapshot: InboxOptimisticSnapshot = {
  dismissedIds: new Set(),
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

export function dismissInboxPermission(permissionId: string): void {
  const nextDismissed = new Set(snapshot.dismissedIds);
  nextDismissed.add(permissionId);
  const nextErrors = { ...snapshot.errors };
  delete nextErrors[permissionId];
  snapshot = { dismissedIds: nextDismissed, errors: nextErrors };
  emit();
}

export function failInboxPermission(permissionId: string, message: string): void {
  const nextDismissed = new Set(snapshot.dismissedIds);
  nextDismissed.delete(permissionId);
  snapshot = {
    dismissedIds: nextDismissed,
    errors: { ...snapshot.errors, [permissionId]: message },
  };
  emit();
}

export function resetInboxOptimistic(): void {
  snapshot = { dismissedIds: new Set(), errors: {} };
  emit();
}

export function useInboxOptimisticState(): InboxOptimisticSnapshot {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}

export function useInboxPermissionError(permissionId: string): string | null {
  const { errors } = useInboxOptimisticState();
  return errors[permissionId] ?? null;
}

export function filterDismissedInbox(data: InboxResponse, dismissedIds: ReadonlySet<string>): InboxResponse {
  if (dismissedIds.size === 0) return data;
  let removed = 0;
  let removedUnread = 0;
  const items = data.items.filter((item) => {
    const pid = item.permission?.permissionId;
    if (pid && dismissedIds.has(pid)) {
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
