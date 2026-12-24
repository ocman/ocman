/** Set by the backend on a message it definitely did not send or queue. */
export const REFUSED_HEADER = 'X-Ocman-Refused';

/** Nothing was sent or queued, and the message says why. The composer shows it. */
export class SendRefusedError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SendRefusedError';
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
 * Refuses an oversized message before uploading it: a server that stops reading
 * early looks like a lost connection, which the composer would keep retrying.
 */
export function assertMessageFits(message: string, images: { url: string; mime: string }[] = []) {
  // Data URLs are ASCII, so their length is their size. The slack covers the other fields.
  const bytes = new Blob([JSON.stringify(message)]).size + 4096
    + images.reduce((total, image) => total + image.url.length + image.mime.length + 32, 0);
  if (bytes > MAX_MESSAGE_BYTES) throw new MessageTooLargeError(bytes);
}
