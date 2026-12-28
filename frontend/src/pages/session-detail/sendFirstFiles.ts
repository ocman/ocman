import { api, type StartSessionRequest } from '../../lib/api';
import { saveDraft } from '../../lib/composerDraft';
import { recordFailedSend } from '../../lib/failedSends';
import { randomId } from '../../lib/randomId';
import { messageBody, MessageTooLargeError, UnconfirmedSendError } from '../../lib/sendRefused';
import type { AttachedFileRef } from '../../components/assistant/useComposerAttachments';

// Successful uploads survive a failed upload/send retry. The closure owns
// browser Files until delivery, so a route change cannot drop them.
export function sendFirstFiles(send: NonNullable<StartSessionRequest['send']>, files: File[]) {
  messageBody(send, files); // refuse before a session is created and files are uploaded
  const uploaded: AttachedFileRef[] = [];
  const sendId = randomId(); // a retry after a lost answer must not deliver twice
  return async (sessionId: string, platform: string) => {
    for (let i = uploaded.length; i < files.length; i++) {
      const file = files[i];
      const saved = await api.uploadComposerAttachment(sessionId, file, platform);
      uploaded.push({ path: saved.path, name: saved.name || file.name, mime: saved.mime || file.type || 'application/octet-stream' });
    }
    const references = `Attached files saved on disk:\n${uploaded.map((file) => `- ${file.path} (${file.mime})`).join('\n')}`;
    const text = [send.message, references].filter(Boolean).join('\n\n');
    try {
      await api.sendMessage(sessionId, text, send.images, send.model, send.agent, send.reasoning, platform, undefined, undefined, sendId);
    } catch (error) {
      const tooLarge = error instanceof MessageTooLargeError;
      if (!tooLarge && !(error instanceof UnconfirmedSendError)) throw error;
      // Repeating this delivery is wrong: a server or proxy with a lower limit
      // refuses the same payload again, and an unconfirmed one may have arrived.
      // End it here. The failed message keeps the text and the uploaded files.
      recordFailedSend(sessionId, { id: randomId(), text, images: send.images, model: send.model, agent: send.agent,
        reasoning: send.reasoning, final: tooLarge || undefined, error: error.message, failedAt: Date.now() });
      if (tooLarge) saveDraft(sessionId, text, undefined, '');
    }
  };
}
