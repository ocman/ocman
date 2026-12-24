/** Set by the backend on a message it definitely did not send or queue. */
export const REFUSED_HEADER = 'X-Ocman-Refused';

/** Nothing was sent or queued, and the message says why. The composer shows it. */
export class SendRefusedError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SendRefusedError';
  }
}
