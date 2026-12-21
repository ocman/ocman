import { SessionSwitchDivider } from '../assistant/ConversationDivider';

const ROLES: Record<string, string> = { user: 'User', assistant: 'Assistant' };

export function HandoffBrief({ history }: { history: string }) {
  const lines = history.split('\n').filter(Boolean).map((line) => {
    try {
      const [role, body] = JSON.parse(line) as [string, string];
      return `${ROLES[role] ?? role}: ${body}`;
    } catch {
      return line;
    }
  });
  return <section aria-label="Session switched">
    <SessionSwitchDivider />
    <details className="oc-handoff-details">
      <summary>Context from earlier conversation</summary>
      <div className="oc-msg-body oc-skill-called-body">{lines.join('\n')}</div>
    </details>
  </section>;
}
