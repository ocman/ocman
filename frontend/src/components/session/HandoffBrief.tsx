import { ContextDisclosure } from '../assistant/ContextDisclosure';
import { FeedbackBlock } from '../assistant/TaskNotification';
import styles from './HandoffBrief.module.css';

const ROLES: Record<string, string> = { user: 'User', assistant: 'Assistant' };

function HandoffHistory({ history }: { history: string }) {
  const lines = history.split('\n').filter(Boolean).map((line) => {
    try {
      const [role, body] = JSON.parse(line) as [string, string];
      return `${ROLES[role] ?? role}: ${body}`;
    } catch {
      return line;
    }
  });
  return <div className={styles.history}>{lines.join('\n')}</div>;
}

export function HandoffBrief({ history }: { history: string }) {
  return <FeedbackBlock label="Session switched" title="Session switched">
    <ContextDisclosure className="oc-handoff-details" label="Context from earlier conversation">
      <HandoffHistory history={history} />
    </ContextDisclosure>
  </FeedbackBlock>;
}
