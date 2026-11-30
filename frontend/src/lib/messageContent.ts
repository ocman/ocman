import type { ThreadMessageLike } from '@assistant-ui/react';
import type { ImageItem, ToolCallItem } from './convertToolPart';

export function createMessageContent(role: 'user' | 'assistant') {
  const textPieces: string[] = [];
  const imageParts: ImageItem[] = [];
  const toolCalls: ToolCallItem[] = [];
  const ordered: ({ type: 'text'; text: string } | ImageItem | ToolCallItem)[] = [];
  let textOffset = 0;
  let imageOffset = 0;
  let toolOffset = 0;

  function flushText() {
    if (textOffset === textPieces.length) return;
    ordered.push({ type: 'text', text: textPieces.slice(textOffset).join('\n\n') });
    textOffset = textPieces.length;
  }

  // A non-text part ends the current Markdown block. Keep a tool's images
  // directly after the call that produced them.
  function flushPart() {
    if (role !== 'assistant' || (imageOffset === imageParts.length && toolOffset === toolCalls.length)) return;
    flushText();
    ordered.push(...toolCalls.slice(toolOffset), ...imageParts.slice(imageOffset));
    toolOffset = toolCalls.length;
    imageOffset = imageParts.length;
  }

  function finish(): ThreadMessageLike['content'] {
    if (role === 'assistant' && ordered.length) {
      flushText();
      return ordered;
    }
    const text = textPieces.join('\n\n');
    // User messages cannot contain tool calls in assistant-ui.
    if (!imageParts.length) return text;
    return text ? [{ type: 'text', text }, ...imageParts] : imageParts;
  }

  return { textPieces, imageParts, toolCalls, flushPart, finish };
}
