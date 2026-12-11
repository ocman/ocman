import type { CSSProperties, KeyboardEvent } from 'react';
import { Button } from '../Control';
import { stepEffort } from './effortLevels';
import styles from './EffortSlider.module.css';

export interface EffortSliderProps {
  /** Model options in display order, without the default sentinel. */
  options: string[];
  /** '' is the platform default. */
  value: string;
  onChange: (value: string) => void;
  /** Enter on a level: use it now. */
  onConfirm?: (value: string) => void;
}

/** Reasoning choices, with Default first. */
export function EffortSlider({ options, value, onChange, onConfirm }: EffortSliderProps) {
  const levels = ['', ...options];
  const index = Math.max(0, levels.indexOf(value));
  const fill = levels.length > 1 ? index / (levels.length - 1) : 0;
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Enter' && onConfirm) {
      event.preventDefault();
      event.stopPropagation();
      onConfirm(levels[Number((event.target as HTMLElement).dataset.index ?? index)]);
      return;
    }
    const direction = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : event.key === 'ArrowLeft' || event.key === 'ArrowUp' ? -1 : 0;
    if (!direction) return;
    event.preventDefault();
    event.stopPropagation();
    const next = stepEffort(options, value, direction);
    onChange(next);
    event.currentTarget.querySelectorAll<HTMLButtonElement>('button')[levels.indexOf(next)]?.focus();
  };
  return (
    <div className={styles.root}>
      <div className={styles.label} aria-hidden="true">Reasoning effort</div>
      <div className={styles.scroller}>
        <div className={styles.track} role="radiogroup" aria-label="Reasoning level" onKeyDown={onKeyDown}
          style={{ '--oc-effort-fill': fill, '--oc-effort-count': levels.length } as CSSProperties}>
          {levels.map((level, i) => (
            <Button key={level} type="button" variant="ghost" size="small" role="radio" aria-checked={i === index} data-index={i}
              tabIndex={i === index ? 0 : -1} className={styles.stop} data-passed={i < index || undefined} onClick={() => onChange(level)}>
              <span className={styles.dot} aria-hidden="true" />
              <span className={styles.level}>{level || 'default'}</span>
            </Button>
          ))}
        </div>
      </div>
    </div>
  );
}
