import { useCallback, useState, type SubmitEvent } from 'react';
import { defaultCustomSnoozeDeadline } from '../lib/snooze';
import { Button, TextField } from './Control';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { ModalFooter } from './ModalFooter';
import styles from './SnoozeDialog.module.css';

export function SnoozeDialog({ busy, error, prefill, onClose, onSnooze }: {
  busy: boolean; error: string; prefill: boolean; onClose: () => void; onSnooze: (until: number) => void;
}) {
  const [{ date, time, defaultUntil }, setWakeUp] = useState<{ date: string; time: string; defaultUntil?: number }>(() => {
    if (!prefill) return { date: '', time: '08:00' };
    const defaultUntil = defaultCustomSnoozeDeadline();
    const local = new Date(defaultUntil - new Date(defaultUntil).getTimezoneOffset() * 60_000).toISOString();
    return { date: local.slice(0, 10), time: local.slice(11, 16), defaultUntil };
  });
  const [now, setNow] = useState(Date.now);
  const until = defaultUntil ?? new Date(`${date}T${time}`).getTime();
  const valid = Number.isFinite(until) && until > now;
  const submit = useCallback((event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault();
    const current = Date.now();
    setNow(current);
    if (!busy && until > current) onSnooze(until);
  }, [busy, until, onSnooze]);
  return <Modal label="Snooze conversation" onClose={onClose} canClose={!busy}>
    <ModalHeader title="Snooze conversation" closeLabel="Close snooze dialog" onClose={onClose} canClose={!busy} />
    <form className={styles.form} onSubmit={submit}>
      <p className={styles.description}>Hide this conversation until a time that works for you.</p>
      <div className={styles.fields}>
        <label className={styles.field}>Date<TextField type="date" aria-label="Wake-up date" data-autofocus value={date} onChange={(event) => { setWakeUp({ date: event.target.value, time }); setNow(Date.now()); }} disabled={busy} required /></label>
        <label className={styles.field}>Time<TextField type="time" aria-label="Wake-up time" value={time} onChange={(event) => { setWakeUp({ date, time: event.target.value }); setNow(Date.now()); }} disabled={busy} required /></label>
      </div>
      <p className={styles.description} role="status">{valid ? `Wakes ${new Date(until).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}` : date ? 'Choose a date and time in the future.' : 'Times use your local timezone.'}</p>
      {error && <p className={styles.error} role="alert">{error}</p>}
      <ModalFooter label="Snooze actions">
        <Button type="button" onClick={onClose} disabled={busy}>Cancel</Button>
        <Button type="submit" variant="accent" disabled={busy || !valid}>{busy ? 'Snoozing...' : 'Snooze'}</Button>
      </ModalFooter>
    </form>
  </Modal>;
}
