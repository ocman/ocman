import type { CSSProperties, KeyboardEvent } from 'react';
import { Button } from '../Control';
import { effortDescription, stepEffort } from './effortLevels';
import styles from './EffortSlider.module.css';

export interface EffortSliderProps {
  options: string[];
  /** '' is the platform default. */
  value: string;
  onChange: (value: string) => void;
  /** Enter on a level: use it now. */
  onConfirm?: (value: string) => void;
}

/** A stepped track of reasoning levels, Default first. A radio group for assistive tech. */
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
      <div className={styles.row}>
        <span className={styles.label} aria-hidden="true">Effort</span>
        <div className={styles.track} role="radiogroup" aria-label="Reasoning level" onKeyDown={onKeyDown}
          style={{ '--oc-effort-fill': fill, '--oc-effort-count': levels.length } as CSSProperties}>
          {levels.map((level, i) => (
            <Button key={level} type="button" variant="ghost" size="compact" role="radio" aria-checked={i === index} data-index={i}
              tabIndex={i === index ? 0 : -1}
              className={[styles.stop, i < index && styles.passed, !level && styles.isDefault].filter(Boolean).join(' ')}
              onClick={() => onChange(level)}>
              <i aria-hidden="true" />
              <span>{level || 'default'}</span>
            </Button>
          ))}
        </div>
      </div>
      <div className={styles.desc} aria-live="polite">{effortDescription(levels[index])}</div>
    </div>
  );
}
