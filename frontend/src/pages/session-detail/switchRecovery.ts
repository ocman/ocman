import { getDraft, getDraftEdits, getDraftVersion } from '../../lib/composerDraft';
import type { AttachedImage } from '../../components/assistant/Composer';
import type { AttachedFileRef } from '../../components/assistant/useComposerAttachments';

export type Attachments = { images: AttachedImage[]; files: AttachedFileRef[] };
/** A failed switching send's error and attachments, waiting for a composer to show them. */
export type Retry = {
  platform: string; error: string; attachments: Attachments;
  /** Set when a newer draft replaced the failed one: the prompt waits to be restored instead of joining that draft. */
  apart?: { text: string };
};

// Module scope outlives the platform-keyed page boundaries; keyed by conversation.
const retries = new Map<string, Retry>();
// Attachment edits per conversation, from any composer mount.
const edits = new Map<string, number>();
// The open composer of each conversation, which can take a recovery live.
const open = new Map<string, { platform: string; take: (retry: Retry) => void }>();

export function takeRetry(sessionId: string, platform: string): Retry | undefined {
  const pending = retries.get(sessionId);
  return pending?.platform === platform ? pending : undefined;
}

export function dropRetry(sessionId: string) {
  retries.delete(sessionId);
}

export function noteAttachmentEdit(sessionId: string) {
  edits.set(sessionId, (edits.get(sessionId) ?? 0) + 1);
}

/** Registers the mounted composer that a late failure can hand its recovery to. */
export function openComposer(sessionId: string, platform: string, take: (retry: Retry) => void) {
  const entry = { platform, take };
  open.set(sessionId, entry);
  return () => { if (open.get(sessionId) === entry) open.delete(sessionId); };
}

/** Snapshots the conversation's draft when a submission starts; `untouched` is
 *  true while no composer has since edited its text or attachments. */
export function submission(sessionId: string, draftKey: string) {
  const version = getDraftVersion(draftKey);
  const text = getDraft(draftKey);
  const typed = getDraftEdits(draftKey);
  const edited = edits.get(sessionId) ?? 0;
  return { untouched: () => getDraftVersion(draftKey) === version && getDraft(draftKey) === text &&
    getDraftEdits(draftKey) === typed && (edits.get(sessionId) ?? 0) === edited };
}

/** Keeps a failed submission's recovery for the next composer, or hands it to the open one. */
export function keepRetry(sessionId: string, retry: Retry, live: boolean) {
  const current = open.get(sessionId);
  if (!live && current?.platform === retry.platform) { current.take(retry); return; }
  retries.set(sessionId, retry);
}
