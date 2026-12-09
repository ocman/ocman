export interface InboxItem {
  id: string;
  title: string;
  body: string;
  createdAt: number;
  readAt?: number;
  archivedAt?: number;
  pinned?: boolean;
  pinnedAt?: number;
  remoteId: string;
  category?: 'permission' | 'factory' | 'routine' | 'general';
  session?: {
    platform: string;
    sessionId: string;
    title?: string;
  };
  permission?: {
    platform: string;
    sessionId: string;
    permissionId: string;
    permission: string;
    patterns: string[];
    always?: string[];
    metadata?: Record<string, unknown>;
  };
}

export interface InboxResponse {
  items: InboxItem[];
  localInstanceId?: string;
  /** Present on a paged list when older messages remain. */
  nextCursor?: string;
  /** Machines left out of an archive page because they must be updated to page it. */
  unavailableRemotes?: string[];
  /** @deprecated Always zero. Read state lives on each item. */
  unreadTotal: number;
}
