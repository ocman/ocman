import { useContext, useState } from 'react';
import { createPortal } from 'react-dom';
import { Button } from '../../components/Control';
import { ToggleField } from '../../components/ToggleField';
import { PhoneSettingsContext } from '../../components/assistant/phoneSettingsContext';
import { PhoneSettingsRow } from '../../components/assistant/PhoneSettingsRow';
import phoneStyles from '../../components/assistant/PhoneSettings.module.css';
import type { UseAutoApproveResult } from '../../lib/useAutoApprove';

export function SessionAutoApproveToggle({ autoApprove }: { autoApprove: UseAutoApproveResult }) {
  const { enabled, ready, loadError, readOnlyReason, retry, toggleError, setEnabled } = autoApprove;
  const [saving, setSaving] = useState(false);
  const phone = useContext(PhoneSettingsContext);
  const toggle = () => {
    setSaving(true);
    void setEnabled(!enabled).finally(() => setSaving(false));
  };
  const problems = <>
    {toggleError && <span role="alert">{toggleError}</span>}
    {readOnlyReason && <span>{readOnlyReason}</span>}
    {loadError && <span role="alert">Could not refresh auto-approve. <Button type="button" size="small" onClick={retry}>Retry auto-approve</Button></span>}
  </>;
  if (phone) return phone.autoApprove && createPortal(<>
    <PhoneSettingsRow label="Auto-approve" description="An AI reviewer approves safe requests for you" icon={<i className="bi bi-shield-check" />}>
      <ToggleField label="Auto-approve" checked={enabled} disabled={!ready || saving} onChange={toggle} />
    </PhoneSettingsRow>
    {(toggleError || readOnlyReason || loadError) && <div className={phoneStyles.problem}>{problems}</div>}
  </>, phone.autoApprove);
  return <>
    <Button type="button" size="small" variant="ghost" aria-pressed={enabled}
      disabled={!ready || saving} title="Use Ocman's AI reviewer for permission prompts in this session"
      onClick={toggle}>
      Auto-approve
    </Button>
    {problems}
  </>;
}
