import type { ReactNode } from 'react';

// Mirrors internal/sessionhandoff/history.go: after a platform switch the first
// prompt carries earlier visible turns for the new agent, ahead of the request.
const SEPARATOR = '\nEnd of Ocman history. Current user request:\n';
const ROLES: Record<string, string> = { user: 'User', assistant: 'Assistant' };

export interface Handoff { brief: string; rest: string }

function parse(text: string, prefix: string): Handoff | null {
  if (!text.startsWith(prefix)) return null;
  const end = text.indexOf(SEPARATOR, prefix.length);
  if (end < 0) return null;
  const lines = text.slice(prefix.length, end).split('\n').filter(Boolean).map((line) => {
    try {
      const [role, body] = JSON.parse(line) as [string, string];
      return `${ROLES[role] ?? role}: ${body}`;
    } catch {
      return line;
    }
  });
  return { brief: lines.join('\n'), rest: text.slice(end + SEPARATOR.length) };
}

/** Parses the brief lazily; only switched conversations carry one. */
export function HandoffBrief({ text, prefix, children }: { text: string; prefix: string; children: (handoff: Handoff | null) => ReactNode }) {
  return children(parse(text, prefix));
}
