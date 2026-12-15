import { useState } from 'react';
import { SelectField } from '../../components/Control';
import { InlineAlert } from '../../components/InlineAlert';
import { postJSON } from '../../lib/api';
import { useCapabilities } from '../../lib/useCapabilities';

type Props = {
  sessionId: string;
  platform: string;
  disabled?: boolean;
  onSwitch: (target: string) => void;
};

export function PlatformSwitch({ sessionId, platform, disabled, onSwitch }: Props) {
  const entries = useCapabilities()?.platforms ?? [];
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const current = entries.find(entry => entry.id === platform);
  if (!current || !sessionId.startsWith('ocm_')) return null;
  const targets = entries.filter(entry => entry.remoteId === current.remoteId &&
    (entry === current || (entry.available && entry.capabilities.composer)));
  if (targets.length < 2) return null;

  async function change(target: string) {
    setPending(true);
    setError('');
    try {
      await postJSON(`/api/session/${encodeURIComponent(sessionId)}/switch-platform?platform=${encodeURIComponent(platform)}`, { platform: target });
      onSwitch(target);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not switch platforms');
    } finally {
      setPending(false);
    }
  }

  return <>
    <SelectField aria-label="Switch platform" title="Continue on another platform with recent conversation text" value={platform}
      disabled={disabled || pending} onChange={event => void change(event.target.value)}>
      {targets.map(entry => <option key={entry.id} value={entry.id}>{entry.displayName}</option>)}
    </SelectField>
    {pending && <span role="status">Switching platform…</span>}
    {error && <InlineAlert>{error}</InlineAlert>}
  </>;
}
