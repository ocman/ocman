import { createPortal } from 'react-dom';
import { Button } from '../../components/Control';
import { Modal } from '../../components/Modal';
import { ModalFooter } from '../../components/ModalFooter';
import { ModalHeader } from '../../components/ModalHeader';
import type { SwitchConfirmation, SwitchItem } from './platformSwitchSend';

function ItemList({ heading, items }: { heading: string; items: SwitchItem[] }) {
  if (items.length === 0) return null;
  return <section aria-label={heading}>
    <strong>{heading}</strong>
    <ul>{items.map((item, i) => <li key={`${item.kind}:${i}`}>{item.description}</li>)}</ul>
  </section>;
}

/** Lists the work a platform switch stops or carries over before sending. */
export function SwitchConfirmDialog({ platformName, confirmation, onSettle }: {
  platformName: string;
  confirmation: SwitchConfirmation;
  onSettle: (confirmed: boolean) => void;
}) {
  const stops = confirmation.items.filter(item => item.action === 'stop');
  const title = `Switch to ${platformName}?`;
  return createPortal(<Modal label={title} onClose={() => onSettle(false)}>
    <ModalHeader title={title} description="Your message is sent after the switch." onClose={() => onSettle(false)} closeLabel="Close" />
    <ItemList heading="Switching will stop:" items={stops} />
    <ItemList heading="Ocman will move:" items={confirmation.items.filter(item => item.action === 'move')} />
    <ModalFooter label="Confirmation actions">
      <Button data-autofocus={stops.length > 0 ? '' : undefined} onClick={() => onSettle(false)}>Cancel</Button>
      <Button data-autofocus={stops.length > 0 ? undefined : ''} variant={stops.length > 0 ? 'danger' : 'accent'}
        onClick={() => onSettle(true)}>Switch and send</Button>
    </ModalFooter>
  </Modal>, document.body);
}
