import { useCallback, useMemo, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import type { AgentInfo } from '../../lib/api';
import { agentColor } from '../../lib/agentColor';
import { useDismissOnEscape } from '../../lib/useDismissOnEscape';
import { Button } from '../Control';
import { Modal } from '../Modal';
import { ModalHeader } from '../ModalHeader';
import { ModalReturnFocusContext } from '../ModalReturnFocusContext';
import { ModelLabel, ModelLogo } from '../ModelLogo';
import { PlatformBadge } from '../PlatformBadge';
import { PhoneSettingsRow } from './PhoneSettingsRow';
import { PhoneSettingsContext } from './phoneSettingsContext';
import styles from './PhoneSettings.module.css';

export interface PhoneSettingsProps {
  platform?: string;
  /** Owning machine of an existing remote session. */
  machineName?: string;
  /** The composer cannot change the model or agent right now. */
  disabled: boolean;
  agentSelection: boolean;
  effectiveAgent: string;
  agentsLoaded?: boolean;
  agents?: AgentInfo[];
  openAgentPicker: () => void;
  hasModels: boolean;
  modelUnavailable: boolean;
  modelLabel: string;
  effectiveModel: string;
  openModelPicker: () => void;
  hasReasoning: boolean;
  selectedReasoning?: string;
  openReasoningPicker: () => void;
  permissionControl?: ReactNode;
}

/**
 * The phone composer's settings: one button naming the model, and a sheet with
 * a row per setting. Permission and auto-approve rows are filled in by
 * `permissionControl` through PhoneSettingsContext.
 */
export function PhoneSettings({
  platform, machineName, disabled, agentSelection, effectiveAgent, agentsLoaded, agents, openAgentPicker,
  hasModels, modelUnavailable, modelLabel, effectiveModel, openModelPicker,
  hasReasoning, selectedReasoning, openReasoningPicker, permissionControl,
}: PhoneSettingsProps) {
  const [open, setOpen] = useState(false);
  const [permission, setPermission] = useState<HTMLElement | null>(null);
  const [autoApprove, setAutoApprove] = useState<HTMLElement | null>(null);
  const summaryRef = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setOpen(false), []);
  useDismissOnEscape(close, open);
  const slots = useMemo(() => ({ permission, autoApprove, close }), [permission, autoApprove, close]);
  const reasoning = selectedReasoning || 'default';
  const model = modelLabel || 'Choose model';
  const agent = effectiveAgent || 'Choose agent';
  const summary = hasModels ? [model, ...(hasReasoning ? [reasoning] : [])].join(', ') : agentSelection ? agent : '';
  const openPicker = (picker: () => void) => () => { close(); picker(); };

  // Clicks inside must not reach the composer, where a click can launch the session.
  return <div className={styles.root} onClick={(event) => event.stopPropagation()}>
    <Button ref={summaryRef} type="button" className={styles.summary} aria-haspopup="dialog"
      aria-label={`Session settings${summary && `: ${summary}`}${modelUnavailable ? ' (provider not connected)' : ''}`} onClick={() => setOpen(true)}>
      {modelUnavailable && <i className={`bi bi-exclamation-triangle-fill ${styles.warning}`} aria-hidden="true" />}
      {hasModels && modelLabel
        ? <ModelLabel model={effectiveModel}><span className={styles.name}>{modelLabel}</span></ModelLabel>
        : <span className={styles.name}>{summary || 'Settings'}</span>}
      {hasModels && hasReasoning && <span className={styles.reasoning}>{reasoning}</span>}
      <i className="bi bi-chevron-down" aria-hidden="true" />
    </Button>
    <PhoneSettingsContext value={slots}>{permissionControl}</PhoneSettingsContext>
    {open && createPortal(
      <ModalReturnFocusContext value={summaryRef}>
        <Modal label="Session settings" onClose={close} backdropClassName={styles.backdrop} dialogClassName={styles.sheet}>
          <ModalHeader title="Session settings" closeLabel="Close session settings" onClose={close} className={styles.header} />
          {hasModels && <PhoneSettingsRow label="Model" value={model} name={`Model: ${model}`} disabled={disabled}
            description={modelUnavailable ? 'Its provider is not connected on this machine' : undefined}
            icon={modelLabel ? <ModelLogo model={effectiveModel} /> : <i className="bi bi-cpu" />} onClick={openPicker(openModelPicker)} />}
          {hasModels && hasReasoning && <PhoneSettingsRow label="Reasoning" value={reasoning} name={`Reasoning: ${reasoning}`} disabled={disabled}
            icon={<i className="bi bi-lightbulb" />} onClick={openPicker(openReasoningPicker)} />}
          {agentSelection && <PhoneSettingsRow label="Agent" value={agent} name={`Agent: ${agent}`} disabled={disabled}
            icon={effectiveAgent && agentsLoaded
              ? <span className="oc-agent-swatch" style={{ background: agentColor(effectiveAgent, agents) }} />
              : <i className="bi bi-person" />}
            onClick={openPicker(openAgentPicker)} />}
          <div ref={setPermission} />
          <div ref={setAutoApprove} />
          {platform && <PhoneSettingsRow label="Platform" icon={<i className="bi bi-terminal" />} value={<PlatformBadge platform={platform} alwaysShow />} />}
          {machineName && <PhoneSettingsRow label="Machine" icon={<i className="bi bi-hdd-network" />} value={machineName} />}
        </Modal>
      </ModalReturnFocusContext>, document.body)}
  </div>;
}
