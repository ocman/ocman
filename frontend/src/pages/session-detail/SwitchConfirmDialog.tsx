import type { SwitchConfirmation, SwitchItem } from './platformSwitchSend';

function ItemList({ heading, items }: { heading: string; items: SwitchItem[] }) {
  if (items.length === 0) return null;
  return <section aria-label={heading}>
    <strong>{heading}</strong>
    <ul>{items.map((item, i) => <li key={`${item.kind}:${i}`}>{item.description}</li>)}</ul>
  </section>;
}

/** The confirmation details listing the work a platform switch stops or carries over. */
export function SwitchConfirmDetails({ confirmation }: { confirmation: SwitchConfirmation }) {
  return <>
    <ItemList heading="Switching will stop:" items={confirmation.items.filter(item => item.action === 'stop')} />
    <ItemList heading="Ocman will move:" items={confirmation.items.filter(item => item.action === 'move')} />
  </>;
}
