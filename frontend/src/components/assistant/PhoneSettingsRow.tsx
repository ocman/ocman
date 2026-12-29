import type { ReactNode } from 'react';
import { Button } from '../Control';
import styles from './PhoneSettings.module.css';

/** One line of the phone settings sheet: a button when it opens a picker, otherwise static. */
export function PhoneSettingsRow({ icon, label, description, value, name, disabled, onClick, children }: {
  icon: ReactNode;
  label: string;
  description?: string;
  /** Current value, shown at the end of the row. */
  value?: ReactNode;
  /** Accessible name of an actionable row, e.g. "Model: Opus". */
  name?: string;
  disabled?: boolean;
  onClick?: () => void;
  /** A control to use in place of the value, such as a toggle. */
  children?: ReactNode;
}) {
  const content = <>
    <span className={styles.icon} aria-hidden="true">{icon}</span>
    <span className={styles.copy}>
      <span>{label}</span>
      {description && <span className={styles.description}>{description}</span>}
    </span>
    {children ?? <span className={styles.value}>{value}</span>}
  </>;
  if (!onClick) return <div className={styles.row}>{content}</div>;
  return <Button type="button" className={styles.row} aria-label={name} disabled={disabled} onClick={onClick}>
    {content}
    <i className={`bi bi-chevron-right ${styles.chevron}`} aria-hidden="true" />
  </Button>;
}
