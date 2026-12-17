const ROLES: Record<string, string> = { user: 'User', assistant: 'Assistant' };

export function HandoffBrief({ history, messageId }: { history: string; messageId?: string }) {
  const lines = history.split('\n').filter(Boolean).map((line) => {
    try {
      const [role, body] = JSON.parse(line) as [string, string];
      return `${ROLES[role] ?? role}: ${body}`;
    } catch {
      return line;
    }
  });
  return <section className="oc-msg oc-msg-system" aria-label="Session switched" data-message-id={messageId}>
    <div className="oc-msg-body oc-system-note">
      <strong><i className="bi bi-info-circle" aria-hidden="true" /> Session switched</strong>
      <details className="oc-handoff-details">
        <summary>Context from earlier conversation</summary>
        <div className="oc-skill-called-body">{lines.join('\n')}</div>
      </details>
    </div>
  </section>;
}
