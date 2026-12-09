// Extras that fade in with an emotion, drawn in local face coordinates.
// Each builder adds its elements to the group and returns a per-frame update.
import { clamp, wave } from './geometry';

const SVGNS = 'http://www.w3.org/2000/svg';
const DROP = 'M0 -7 C 3 -2, 5 1, 5 3.5 A5 5 0 0 1 -5 3.5 C -5 1, -3 -2, 0 -7 Z';
const TEAR = '#89dceb', MAUVE = '#cba6f7', GREEN = '#a6e3a1';

export function svgEl<K extends keyof SVGElementTagNameMap>(tag: K, attrs: Record<string, string | number>, parent?: Element): SVGElementTagNameMap[K] {
  const e = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, String(v));
  parent?.appendChild(e);
  return e;
}

const phase = (t: number, period: number, delay = 0) => ((((t - delay) % period) + period) % period) / period;
const set = (e: Element, attrs: Record<string, string | number>) => { for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, String(v)); };

export type AccessoryUpdate = (t: number) => void;

export const ACCESSORIES = {
  tears(g: SVGGElement): AccessoryUpdate {
    const drops = ([[-22, 14, 0.9, 0], [22, 16, 1.1, 0.8]] as const).map(([x, y, s, delay]) => ({ x, y, s, delay, e: svgEl('path', { d: DROP, fill: TEAR }, g) }));
    return (t) => drops.forEach((d) => {
      const p = phase(t, 1.6, d.delay);
      set(d.e, { transform: `translate(${d.x} ${d.y + 14 * p * p}) scale(${d.s})`, opacity: p < 0.15 ? p / 0.15 : 1 - (p - 0.15) / 0.85 });
    });
  },
  sweat(g: SVGGElement): AccessoryUpdate {
    const e = svgEl('path', { d: DROP, fill: TEAR }, g);
    return (t) => {
      const p = phase(t, 2.4);
      set(e, { transform: `translate(33 ${-26 + 8 * p * p}) scale(1.1)`, opacity: p < 0.2 ? p / 0.2 : p > 0.8 ? (1 - p) / 0.2 : 1 });
    };
  },
  zzz(g: SVGGElement): AccessoryUpdate {
    const stroke = { fill: 'none', stroke: MAUVE, 'stroke-width': 3, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' };
    const zs = ([['M-4 -4 L4 -4 L-4 4 L4 4', 16, -26, 0], ['M-3 -3 L3 -3 L-3 3 L3 3', 27, -39, 1.5]] as const)
      .map(([d, x, y, delay]) => ({ x, y, delay, e: svgEl('path', { d, ...stroke }, g) }));
    return (t) => zs.forEach((z) => {
      const p = phase(t, 3, z.delay);
      set(z.e, { transform: `translate(${z.x + 4 * p} ${z.y + 4 - 10 * p}) scale(${0.6 + 0.5 * p})`, opacity: p < 0.3 ? p / 0.3 : 1 - (p - 0.3) / 0.7 });
    });
  },
  think(g: SVGGElement): AccessoryUpdate {
    const dots = ([[12, -30, 3], [20, -37, 3.5], [28, -45, 4]] as const).map(([cx, cy, r]) => svgEl('circle', { cx, cy, r, fill: MAUVE }, g));
    return (t) => dots.forEach((e, i) => {
      e.setAttribute('opacity', String(0.2 + 0.8 * clamp(Math.exp(-(((phase(t, 1.8, i * 0.3) - 0.3) / 0.15) ** 2)))));
    });
  },
  shades(g: SVGGElement): AccessoryUpdate {
    svgEl('path', {
      d: 'M-36 -8 L-8 -8 L-10 6 Q-12 10 -16 10 L-28 10 Q-34 10 -35 6 Z M36 -8 L8 -8 L10 6 Q12 10 16 10 L28 10 Q34 10 35 6 Z',
      fill: '#11111b', stroke: GREEN, 'stroke-width': 4, 'stroke-linejoin': 'round',
    }, g);
    svgEl('path', { d: 'M-8 -6 L8 -6', stroke: GREEN, 'stroke-width': 4, 'stroke-linecap': 'round' }, g);
    const glint = svgEl('path', { d: 'M-30 -4 L-24 -4', stroke: '#fff', 'stroke-width': 2.5, 'stroke-linecap': 'round' }, g);
    return (t) => glint.setAttribute('opacity', String(0.2 + 0.7 * wave(t, 3) ** 8));
  },
};

export type AccessoryName = keyof typeof ACCESSORIES;
export const ACCESSORY_NAMES = Object.keys(ACCESSORIES) as AccessoryName[];
