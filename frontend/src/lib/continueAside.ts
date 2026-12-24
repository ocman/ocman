import { api } from './api';
import { useApiStore } from './apiStore';
import { asidesAPI } from './asides';
import { recordFailedSend } from './failedSends';
import { randomId } from './randomId';

/** Starts a normal session from an aside, the same way the New session page does. */
export async function continueAside(session: { id: string; platform: string; remoteId?: string }, number: number) {
  const { title, message, directory, model } = await asidesAPI.start(session.id, session.platform, number);
  const started = await api.startSession({ directory, platform: session.platform, remoteId: session.remoteId || 'local', title, prompt: title, send: { message, model } });
  if (!started.sessionId) throw new Error('Session creation returned no session');
  if (!started.firstMessageSent) recordFailedSend(started.sessionId, {
    id: randomId(), text: message, model, error: started.firstMessageError || 'First message was not sent.', failedAt: Date.now(),
  });
  useApiStore.getState().seedNewSession(started.sessionId, started.directory, started.platform, title, started.remoteId);
  return started;
}
