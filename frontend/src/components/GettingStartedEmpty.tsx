import { useUiStore } from '../lib/uiStore';
import { Button } from './Control';
import styles from './GettingStartedEmpty.module.css';

export function GettingStartedEmpty({ compact = false }: { compact?: boolean }) {
  const openProjectPalette = useUiStore((s) => s.openProjectPalette);
  return (
    <div
      data-testid="getting-started-empty"
      className={`${styles.root}${compact ? ` ${styles.compact}` : ''}`}
    >
      <strong className={styles.heading}>No sessions yet</strong>
      <p className={styles.copy}>
        Choose a project directory to start your first session. You can manage platform connections in Settings.
      </p>
      <Button
        type="button"
        variant="accent"
        className={styles.action}
        onClick={openProjectPalette}
      >
        + New project
      </Button>
      <p className={styles.tip}>
        Tip: press <kbd>Alt</kbd>+<kbd>N</kbd> any time to start a session in a known project.
      </p>
    </div>
  );
}
