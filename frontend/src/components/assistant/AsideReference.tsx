import { useContext, useId, useState } from 'react';
import './AsideCard.css';
import { asideName } from '../../lib/asides';
import { SharedAsidesContext } from '../../lib/asideShares';
import { useIsPrinting } from '../../lib/useIsPrinting';
import { Button } from '../Control';

/** `@btw-N` in a sent message. Opens what the main agent was given for it. */
export function AsideReference({ number }: { number: number }) {
  const exchanges = useContext(SharedAsidesContext).get(number);
  const [open, setOpen] = useState(false);
  const printing = useIsPrinting(); // the agent got it, so paper shows it too
  const id = useId();
  const name = asideName(number);
  if (!exchanges) return <>@{name}</>;
  return <>
    <Button type="button" size="compact" className="oc-aside-chip" aria-expanded={open} aria-controls={id}
      aria-label={`${name}, shared with the main agent`} onClick={() => setOpen(!open)}>@{name}</Button>
    {(open || printing) && <span id={id} className="oc-aside-shared">
      {exchanges.map((exchange, index) => <span key={index} className="oc-aside-exchange">
        <span className="oc-aside-row"><span className="oc-aside-who">You</span><span className="oc-aside-question">{exchange.question}</span></span>
        <span className="oc-aside-row"><span className="oc-aside-who">btw</span><span className="oc-aside-answer">{exchange.answer}</span></span>
      </span>)}
    </span>}
  </>;
}
