import { useEffect, useRef } from 'react';
import type { MascotEmotion } from './emotions';
import { MascotEngine } from './engine';
import './Mascot.css';

export interface MascotProps {
  /** The emotion to show. Changing it animates from the current state. Defaults to `logo`. */
  emotion?: MascotEmotion;
  /** Width and height in pixels. Defaults to 128. */
  size?: number;
  /** Accessible name. Defaults to "ocman mascot, <emotion>"; pass "" for a decorative mascot. */
  label?: string;
}

const prefersReducedMotion = () => typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

/** ocman's animated mascot. It morphs between emotions, including the logo. */
export function Mascot({ emotion = 'logo', size = 128, label }: MascotProps) {
  const host = useRef<HTMLSpanElement>(null);
  const engine = useRef<{ instance: MascotEngine; clock(): number; wake(): void } | null>(null);
  const initial = useRef(emotion);

  useEffect(() => {
    const instance = new MascotEngine({ emotion: initial.current, reducedMotion: prefersReducedMotion() });
    instance.svg.setAttribute('aria-hidden', 'true');
    host.current?.appendChild(instance.svg);
    const start = performance.now();
    const clock = () => (performance.now() - start) / 1000;
    let frame = 0;
    // Request frames only while something moves; a settled reduced-motion mascot stays idle until woken.
    const tick = (now: number) => {
      instance.render((now - start) / 1000);
      frame = instance.animating ? requestAnimationFrame(tick) : 0;
    };
    const wake = () => { if (!frame) frame = requestAnimationFrame(tick); };
    engine.current = { instance, clock, wake };
    wake();
    return () => {
      cancelAnimationFrame(frame);
      instance.svg.remove();
      engine.current = null;
    };
  }, []);

  useEffect(() => {
    const current = engine.current;
    if (!current) return;
    // Start on the current clock: frames may have paused while at rest.
    void current.instance.set(emotion, { at: current.clock() });
    current.wake();
  }, [emotion]);

  const name = label ?? `ocman mascot, ${emotion}`;
  return <span ref={host} className="oc-mascot" data-emotion={emotion} role={name ? 'img' : undefined} aria-label={name || undefined} aria-hidden={name ? undefined : true}
    style={{ width: size, height: size }} />;
}
