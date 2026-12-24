import { apiFetch, raiseForUnauthorized } from '../../lib/api.requests';
import { messageBody, MessageTooLargeError, REFUSED_HEADER, SendRefusedError } from '../../lib/sendRefused';
import type { AttachedImage } from '../../components/assistant/Composer';

// The wire contract for a send that switches platforms. Keep every field name
// here so the client follows internal/platforms/switching.go in one place.
const CONFIRM_CODE = 'switch-confirm';
const SWITCHED_HEADER = 'X-Ocman-Switched';

/** One entry of the inventory shown before a switch (platforms.SwitchItem). */
export interface SwitchItem {
  kind: string;
  action: 'stop' | 'move';
  description: string;
}

/** The 409 body a switching send returns before it stops or moves work. */
export interface SwitchConfirmation {
  token: string;
  items: SwitchItem[];
}

export interface SwitchSendRequest {
  sessionId: string;
  /** The conversation's current platform; routes the request to its owner. */
  platform: string;
  switchTo: string;
  queue?: boolean;
  message: string;
  images?: AttachedImage[];
  model?: string;
  agent?: string;
  reasoning?: string;
  /** The user was told the message's @btw-N references are shared. */
  shareAsides?: boolean;
  /** The token from a confirmation the user accepted. */
  confirm?: string;
}

export type SwitchSendResult = { kind: 'sent' } | { kind: 'queued' } | { kind: 'confirm'; confirmation: SwitchConfirmation };

/** A failed switching send. `switched` names the platform when the switch
 *  itself completed and only delivery failed. */
export class SwitchSendError extends Error {
  readonly switched?: string;
  constructor(message: string, switched?: string) {
    super(message);
    this.name = 'SwitchSendError';
    this.switched = switched || undefined;
  }
}

function parseConfirmation(body: string): SwitchConfirmation | null {
  try {
    const value = JSON.parse(body) as { code?: unknown; token?: unknown; items?: unknown };
    if (value?.code !== CONFIRM_CODE || typeof value.token !== 'string' || !value.token) return null;
    const items = Array.isArray(value.items) ? value.items.filter((item): item is SwitchItem =>
      !!item && typeof item.description === 'string' && (item.action === 'stop' || item.action === 'move')) : [];
    return { token: value.token, items };
  } catch {
    return null;
  }
}

/** Send a message that switches the conversation to another platform first. */
export async function sendWithSwitch(request: SwitchSendRequest): Promise<SwitchSendResult> {
  const { sessionId, platform, switchTo, confirm, message, images, model, agent, reasoning, shareAsides } = request;
  const body = messageBody({ message, images, model, agent, reasoning, switchTo, shareAsides, ...(request.queue ? { queue: true } : {}), ...(confirm ? { confirm } : {}) });
  let resp: Response;
  try {
    resp = await apiFetch(`/api/session/${encodeURIComponent(sessionId)}/message?platform=${encodeURIComponent(platform)}`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body,
    });
  } catch (reason) {
    // Not a BackendUnavailableError: the composer must not silently retry a switch.
    throw new SwitchSendError(reason instanceof Error && reason.message ? reason.message : 'Could not reach ocman');
  }
  if (resp.status === 202) return { kind: 'queued' };
  if (resp.ok) return { kind: 'sent' };
  await raiseForUnauthorized(resp);
  const reply = (await resp.text().catch(() => '')).trim();
  if (resp.status === 409) {
    const confirmation = parseConfirmation(reply);
    if (confirmation) return { kind: 'confirm', confirmation };
  }
  const switched = resp.headers.get(SWITCHED_HEADER) ?? undefined;
  if (!switched && resp.status === 413) throw new MessageTooLargeError();
  if (!switched && resp.headers.has(REFUSED_HEADER)) throw new SendRefusedError(reply || `HTTP ${resp.status}`);
  throw new SwitchSendError(reply || `HTTP ${resp.status}`, switched);
}
