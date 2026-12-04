import type { Message, PartData } from './api';

/** Recognize standalone injected reminders without hiding user text or attachments. */
export function planModeReminder(message: Message, parts: PartData[]): 'entered' | 'left' | undefined {
  if (message.data.role !== 'user' || parts.length !== 1) return;
  const [part] = parts;
  if (part.type !== 'text' || !(message.data.synthetic || part.synthetic)) return;
  const body = part.text?.trim().match(/^<system-reminder>(.*?)<\/system-reminder>$/s)?.[1].trim();
  if (body?.includes('<system-reminder>') || body?.includes('</system-reminder>')) return;
  if (body?.startsWith('You are in Plan mode.')) return 'entered';
  if (body?.startsWith('You are NO LONGER in Plan mode.')) return 'left';
}
