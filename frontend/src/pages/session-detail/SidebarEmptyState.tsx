import { Button } from '../../components/Control';
import { PageState } from '../../components/PageState';
import { useShortcutLabel } from '../../lib/shortcutRegistry';
import styles from './SidebarEmptyState.module.css';

export function SidebarEmptyState({ hasDrawerSessions, onNewSession }: { hasDrawerSessions: boolean; onNewSession: () => void }) {
  const shortcut = useShortcutLabel('site.project-palette');
  const title = hasDrawerSessions ? 'No sessions in the main list' : 'No sessions yet';

  return (
    <div className={styles.root}>
      <PageState compact icon="bi-chat-dots" title={title} description="Choose a project to start a conversation.">
        <Button type="button" variant="accent" onClick={onNewSession}>
          <i className="bi bi-plus-lg" aria-hidden="true" /> New session
        </Button>
        {shortcut && <p className={styles.shortcut}>Or press <kbd>{shortcut}</kbd></p>}
      </PageState>
    </div>
  );
}
