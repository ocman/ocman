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
  const engine = useRef<MascotEngine | null>(null);
  const initial = useRef(emotion);

  useEffect(() => {
    const instance = new MascotEngine({ emotion: initial.current, reducedMotion: prefersReducedMotion() });
    instance.svg.setAttribute('aria-hidden', 'true');
    host.current?.appendChild(instance.svg);
    engine.current = instance;
    const start = performance.now();
    let frame = requestAnimationFrame(function tick(now) {
      instance.render((now - start) / 1000);
      frame = requestAnimationFrame(tick);
    });
    return () => {
      cancelAnimationFrame(frame);
      instance.svg.remove();
      engine.current = null;
    };
  }, []);

  useEffect(() => {
    void engine.current?.set(emotion);
  }, [emotion]);

  const name = label ?? `ocman mascot, ${emotion}`;
  return <span ref={host} className="oc-mascot" data-emotion={emotion} role={name ? 'img' : undefined} aria-label={name || undefined} aria-hidden={name ? undefined : true}
    style={{ width: size, height: size }} />;
}
