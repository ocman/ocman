/** Set by the backend on a message it definitely did not send or queue. */
export const REFUSED_HEADER = 'X-Ocman-Refused';

/** Nothing was sent or queued, and the message says why. The composer shows it. */
export class SendRefusedError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SendRefusedError';
  }
}

/** Set by the backend on a send whose outcome it does not know. */
export const DELIVERY_HEADER = 'X-Ocman-Delivery';

/** The agent may have the message. Only the user may decide to send it again. */
export class UnconfirmedSendError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'UnconfirmedSendError';
  }
}

/** The backend's bound on a message with its inline images (httpx.MaxSendMessageBody). */
export const MAX_MESSAGE_BYTES = 20 * 1024 * 1024;

/** Sending the same message again can never succeed. */
export class MessageTooLargeError extends SendRefusedError {
  constructor(bytes?: number) {
    const size = bytes ? ` (${Math.ceil(bytes / 1024 / 1024)} MB, the limit is ${MAX_MESSAGE_BYTES / 1024 / 1024} MB)` : '';
    super(`This message is too large to send${size}. Remove or shrink some images and try again.`);
    this.name = 'MessageTooLargeError';
  }
}

/**
 * Serializes a message request, refusing one the backend would. Checked before
 * uploading: a server that stops reading early looks like a lost connection,
 * which the composer would keep retrying. Files not uploaded yet count for the
 * reference the message gains once their path is known.
 */
export function messageBody(request: unknown, files: File[] = []): string {
  // A path is at most 4 KiB; the rest covers JSON escapes and the text around it.
  const references = files.reduce((total, file) => total + 8192 + file.type.length, 0);
  const body = JSON.stringify(request);
  // UTF-8 needs at most three bytes per UTF-16 unit, so most messages skip the count.
  if (body.length * 3 + references <= MAX_MESSAGE_BYTES) return body;
  const bytes = new Blob([body]).size + references;
  if (bytes > MAX_MESSAGE_BYTES) throw new MessageTooLargeError(bytes);
  return body;
}
