import { useState } from 'react';
import { Button } from '../../components/Control';
import type { UseAutoApproveResult } from '../../lib/useAutoApprove';

export function SessionAutoApproveToggle({ autoApprove }: { autoApprove: UseAutoApproveResult }) {
  const { enabled, ready, loadError, readOnlyReason, retry, toggleError, setEnabled } = autoApprove;
  const [saving, setSaving] = useState(false);
  return <>
    <Button type="button" size="small" variant="ghost" aria-pressed={enabled}
      disabled={!ready || saving} title="Use Ocman's AI reviewer for permission prompts in this session"
      onClick={() => {
        setSaving(true);
        void setEnabled(!enabled).finally(() => setSaving(false));
      }}>
      Auto-approve
    </Button>
    {toggleError && <span role="alert">{toggleError}</span>}
    {readOnlyReason && <span>{readOnlyReason}</span>}
    {loadError && <span role="alert">Could not refresh auto-approve. <Button type="button" size="small" onClick={retry}>Retry auto-approve</Button></span>}
  </>;
}
