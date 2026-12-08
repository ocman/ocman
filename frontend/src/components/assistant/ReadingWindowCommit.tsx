import { useContext } from 'react';
import { useAuiState } from '@assistant-ui/react';
import { ReadingWindowContext } from './readingWindowContext';

// Render beside the message list, after its runtime has picked up the fetched
// window. A commit can legitimately omit the saved row (e.g. collapsed work).
export function ReadingWindowCommit({ messageId }: { messageId: string }) {
  const window = useContext(ReadingWindowContext);
  const committed = useAuiState(state => {
    if (!window?.source.some(message => message.id === messageId)) return false;
    const messages = state.thread.messages;
    return messages.length === window.converted.length && messages.every((message, index) => message.id === window.converted[index].id);
  });
  return committed ? <span hidden data-reading-window={messageId} /> : null;
}
