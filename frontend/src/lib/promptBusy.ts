// Both the platform sentinel and the HTTP fallback contain this phrase.
// Other conflicts (including runtime replacement) aren't queueable prompts.
export function isPromptBusy(error: unknown): boolean {
  return error instanceof Error && error.message.includes('session is currently processing a prompt');
}
