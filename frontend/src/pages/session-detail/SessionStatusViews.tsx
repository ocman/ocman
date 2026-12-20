import { Button } from '../../components/Control';
import { InlineAlert } from '../../components/InlineAlert';
import { PageState } from '../../components/PageState';
import { useUiStore } from '../../lib/uiStore';
import styles from './SessionStatusViews.module.css';

export function SessionLoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className={styles.spacing} data-testid="error-banner"><InlineAlert onRetry={onRetry}>{message}</InlineAlert></div>;
}

export function SessionEmptyDetail() {
  const openProjectSessionPalette = useUiStore(state => state.openProjectSessionPalette);
  return <div className={styles.emptyDetail}>
    <PageState icon="bi-chat-dots" title="Start a session" description="Choose a project to start a conversation.">
      <Button type="button" variant="accent" onClick={() => openProjectSessionPalette()}>New session</Button>
    </PageState>
  </div>;
}
