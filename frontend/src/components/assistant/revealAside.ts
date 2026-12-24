/**
 * Brings a side question's card into view. The thread runtime commits the card some
 * frames after it is asked for, and older history shifts the page as it lands, so
 * this holds the card in view until it stays there. Returns a cancel function.
 *
 * Kept out of AssistantThread: React Compiler skips a whole component whose nested
 * callbacks update captured counters, and the thread's scrolling needs it compiled.
 */
export function revealAside(viewport: HTMLElement, number: number, align: (cardTop: number) => void, onSettled: () => void) {
  let frame = 0;
  let attempts = 60;
  let steady = 10;
  const reveal = () => {
    const card = viewport.querySelector<HTMLElement>(`[data-aside="${number}"]`);
    if (card) {
      const visible = viewport.getBoundingClientRect();
      const box = card.getBoundingClientRect();
      if (box.top < visible.top || box.bottom > visible.bottom) align(box.top);
      if (--steady === 0) onSettled();
    }
    if (steady > 0 && attempts-- > 0) frame = requestAnimationFrame(reveal);
  };
  frame = requestAnimationFrame(reveal);
  return () => cancelAnimationFrame(frame);
}
