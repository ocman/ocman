// Emotion building blocks. Each emotion is a face in local face coordinates
// (eyes around x = -22 / 22, mouth around y = 20) plus an idle motion.
// Colors are fixed brand artwork matching public/favicon.svg, not theme tokens.
import { bezier, circle, hex, point, poly, wave, type Pt, type RGB } from './geometry';
import type { AccessoryName } from './accessories';

export const MASCOT_EMOTIONS = Object.freeze([
  'logo', 'flustered', 'happy', 'idle', 'prompt', 'sleepy', 'surprised', 'sad', 'crying', 'angry', 'love',
  'wink', 'thinking', 'confused', 'starstruck', 'smug', 'error', 'laughing', 'worried', 'shy', 'cool',
] as const);
export type MascotEmotion = (typeof MASCOT_EMOTIONS)[number];

export interface Slot { pts: Pt[]; w: number; fill: number; op: number; color: RGB }
export const SLOT_NAMES = ['browL', 'browR', 'eyeL', 'eyeL2', 'eyeR', 'eyeR2', 'mouth'] as const;
export type SlotName = (typeof SLOT_NAMES)[number];

export const MOD_DEFAULTS = {
  ty: 0, sx: 1, sy: 1, rot: 0, fx: 0, fy: 0, eyeSx: 1, eyeSy: 1, eyeRot: 0, eyeTx: 0, eyeTy: 0, eyeLTx: 0,
  eyeROp: 1, eyeRScale: 1, mouthSx: 1, mouthSy: 1, mouthTy: 0, mouthOp: 1, blush: 1,
};
export type Mods = typeof MOD_DEFAULTS;

export interface EmotionSpec {
  kind: 'face' | 'logo';
  /** Kaomoji shown to people, e.g. "(^_^)". */
  label: string;
  slots: Record<SlotName, Slot>;
  blush: number;
  acc: AccessoryName[];
  idle(t: number): Partial<Mods>;
}

const GREEN = hex('#a6e3a1'), PINK = hex('#f38ba8'), YELLOW = hex('#f9e2af'), BLUE = hex('#89b4fa');
const L = -22, R = 22, W = 6.5;

const slot = (pts: Pt[], w = W, o: { fill?: number; op?: number; color?: RGB } = {}): Slot =>
  ({ pts, w, fill: o.fill ?? 0, op: o.op ?? 1, color: o.color ?? GREEN });
const hidden = (x: number, y: number, w = W) => slot(point(x, y), w, { op: 0 });

const chevron = (cx: number, dir: 1 | -1) => slot(poly([cx - 7 * dir, -10], [cx + 7 * dir, 0], [cx - 7 * dir, 10]));
const arc = (cx: number) => slot(bezier([[cx - 8, 4], [cx, -10], [cx + 8, 4]]));
const closed = (cx: number) => slot(bezier([[cx - 8, -2], [cx, 8], [cx + 8, -2]]));
const dot = (cx: number, dx = 0, dy = 0, r = 5) => slot(point(cx + dx, dy), r * 2);
const flat = (cx: number) => slot(poly([cx - 8, 0], [cx + 8, 0]));
const ring = (cx: number, r = 8) => slot(circle(cx, 0, r), 6);
const cross = (cx: number, dir: 1 | -1) => slot(poly([cx - 7 * dir, -7], [cx + 7 * dir, 7]));
const heart = (cx: number) => slot(bezier(
  [[cx, 9], [cx - 12.6, 0], [cx - 10.8, -10.8], [cx - 4.5, -9.9]],
  [[cx - 4.5, -9.9], [cx - 1.8, -9.9], [cx, -7.2], [cx, -5.4]],
  [[cx, -5.4], [cx, -7.2], [cx + 1.8, -9.9], [cx + 4.5, -9.9]],
  [[cx + 4.5, -9.9], [cx + 10.8, -10.8], [cx + 12.6, 0], [cx, 9]],
), 2, { fill: 1, color: PINK });
function star(cx: number) {
  const p: Pt[] = [];
  for (let i = 0; i <= 10; i++) {
    const a = -Math.PI / 2 + (Math.PI * i) / 5, r = i % 2 ? 4.4 : 11;
    p.push([cx + r * Math.cos(a), r * Math.sin(a) + 0.8]);
  }
  return slot(poly(...p), 2, { fill: 1, color: YELLOW });
}

const mouth = {
  flat: () => slot(poly([-8, 20], [8, 20])),
  tiny: () => slot(poly([-4, 21], [4, 21])),
  smile: () => slot(bezier([[-9, 17], [0, 27], [9, 17]])),
  smallSmile: () => slot(bezier([[-6, 19], [0, 25], [6, 19]])),
  frown: () => slot(bezier([[-8, 24], [0, 16], [8, 24]])),
  wavy: () => slot(bezier([[-10, 20], [-5, 15], [0, 20]], [[0, 20], [5, 25], [10, 20]])),
  smirk: () => slot(bezier([[-7, 21], [3, 23], [9, 15]])),
  think: () => slot(poly([-2, 21], [8, 19])),
  o: () => slot(circle(0, 22, 5), 5.5),
  open: () => slot(bezier([[-11, 16], [11, 16]], [[11, 16], [11, 31], [0, 31]], [[0, 31], [-11, 31], [-11, 16]]), W, { fill: 1 }),
};

const brows = (l: Pt[], r: Pt[]): [Slot, Slot] => [slot(poly(...l), 5), slot(poly(...r), 5)];
const brow = {
  angry: () => brows([[-32, -18], [-14, -11]], [[32, -18], [14, -11]]),
  worry: () => brows([[-30, -12], [-15, -18]], [[30, -12], [15, -18]]),
  sad: () => brows([[-30, -12], [-16, -17]], [[30, -12], [16, -17]]),
};

const breathe = (t: number, period = 3, amt = 0.025) => { const k = wave(t, period); return { sx: 1 + amt * k, sy: 1 - amt * k }; };
function hop(t: number, period: number, height = 4) {
  const p = (t / period) % 1, lift = Math.sin(Math.PI * p), d = p < 0.5 ? p : p - 1;
  const land = Math.exp(-((d / 0.09) ** 2));
  return { ty: -height * lift, sx: 1 + 0.05 * land - 0.02 * lift, sy: 1 - 0.06 * land + 0.03 * lift };
}
const blink = (t: number, period: number) => { const p = (t % period) / period; return p > 0.93 && p < 0.99 ? 0.1 : 1; };
const shakeBurst = (t: number, period: number, amp: number) => { const p = (t % period) / period; return p < 0.3 ? amp * Math.sin(p * 20 * Math.PI) : 0; };
function lookAround(t: number) {
  const p = (t % 8) / 8;
  if (p < 0.4) return 0;
  if (p < 0.5) return (p - 0.4) * 30;
  if (p < 0.7) return 3;
  if (p < 0.8) return 3 - (p - 0.7) * 50;
  return -2 * (1 - (p - 0.8) * 5);
}
function heartbeat(t: number) {
  const p = (t % 1.1) / 1.1;
  return 1 + 0.25 * Math.exp(-(((p - 0.15) / 0.06) ** 2)) + 0.15 * Math.exp(-(((p - 0.45) / 0.06) ** 2));
}

interface FaceOptions {
  label: string;
  eyeL: Slot;
  eyeR: Slot;
  eyeL2?: Slot;
  eyeR2?: Slot;
  brows?: [Slot, Slot];
  mouth: Slot;
  blush?: number;
  acc?: AccessoryName[];
  idle?(t: number): Partial<Mods>;
}

function face(o: FaceOptions): EmotionSpec {
  const [browL, browR] = o.brows ?? [hidden(L, -14, 5), hidden(R, -14, 5)];
  return {
    kind: 'face', label: o.label,
    slots: { eyeL: o.eyeL, eyeR: o.eyeR, eyeL2: o.eyeL2 ?? hidden(L, 0, 0), eyeR2: o.eyeR2 ?? hidden(R, 0, 0), browL, browR, mouth: o.mouth },
    blush: o.blush ?? 0.45, acc: o.acc ?? [], idle: o.idle ?? ((t) => breathe(t)),
  };
}

const faces = {
  flustered: face({ label: '(>_<)', eyeL: chevron(L, 1), eyeR: chevron(R, -1), mouth: mouth.flat(), idle: (t) => {
    const k = wave(t, 1.4);
    return { ...breathe(t), eyeSx: 1 + 0.1 * k, eyeSy: 1 - 0.25 * k, fx: Math.sin((2 * Math.PI * t) / 0.7) };
  } }),
  happy: face({ label: '(^_^)', eyeL: arc(L), eyeR: arc(R), mouth: mouth.smile(), blush: 0.55, idle: (t) => ({ ...hop(t, 1.15), eyeTy: -1.5 * wave(t, 1.15) }) }),
  idle: face({ label: '(•_•)', eyeL: dot(L), eyeR: dot(R), mouth: mouth.flat(), blush: 0.35, idle: (t) => ({ ...breathe(t), eyeSy: blink(t, 4), fx: lookAround(t) }) }),
  prompt: face({ label: '(>_ )', eyeL: chevron(L, 1), eyeR: slot(poly([14, 8], [30, 8]), W, { color: BLUE }), mouth: mouth.smallSmile(), blush: 0.4,
    idle: (t) => ({ ...breathe(t), eyeROp: t % 1.1 < 0.55 ? 1 : 0, eyeLTx: 1.5 * wave(t, 2.2) }) }),
  sleepy: face({ label: '(-_-) zz', eyeL: flat(L), eyeR: flat(R), mouth: mouth.tiny(), blush: 0.35, acc: ['zzz'], idle: (t) => breathe(t, 4, 0.04) }),
  surprised: face({ label: '(O_O)', eyeL: ring(L), eyeR: ring(R), mouth: mouth.o(), blush: 0.4, idle: (t) => {
    const s = 1 + 0.15 * wave(t, 2);
    return { ...breathe(t), eyeSx: s, eyeSy: s, mouthSx: s, mouthSy: s };
  } }),
  sad: face({ label: '(._.)', eyeL: dot(L, 0, 2), eyeR: dot(R, 0, 2), brows: brow.sad(), mouth: mouth.frown(), blush: 0.3,
    idle: (t) => ({ ...breathe(t), fy: 2 * wave(t, 4), eyeSy: blink(t, 5) }) }),
  crying: face({ label: '(;_;)', eyeL: closed(L), eyeR: closed(R), mouth: mouth.frown(), blush: 0.5, acc: ['tears'],
    idle: (t) => ({ ...breathe(t), mouthTy: 0.8 * wave(t, 0.4) }) }),
  angry: face({ label: '(`_´)', eyeL: dot(L), eyeR: dot(R), brows: brow.angry(), mouth: mouth.frown(), blush: 0.25,
    idle: (t) => ({ ...breathe(t), fx: shakeBurst(t, 2, 1.5), blush: 1 + 1.4 * wave(t, 2) }) }),
  love: face({ label: '(♥_♥)', eyeL: heart(L), eyeR: heart(R), mouth: mouth.smile(), blush: 0.8,
    idle: (t) => { const s = heartbeat(t); return { ...breathe(t), eyeSx: s, eyeSy: s }; } }),
  wink: face({ label: '(^_-)', eyeL: arc(L), eyeR: flat(R), mouth: mouth.smile(), blush: 0.55, idle: (t) => ({ ...breathe(t), rot: 4 * Math.sin((2 * Math.PI * t) / 3) }) }),
  thinking: face({ label: '(·_·)…', eyeL: dot(L, 3, -3), eyeR: dot(R, 3, -3), mouth: mouth.think(), blush: 0.35, acc: ['think'],
    idle: (t) => ({ ...breathe(t), eyeTx: 2 * wave(t, 4), eyeTy: -wave(t, 4) }) }),
  confused: face({ label: '(o_O)', eyeL: ring(L, 5), eyeR: ring(R, 9), mouth: mouth.wavy(), blush: 0.35,
    idle: (t) => ({ ...breathe(t), rot: 6 * Math.sin((2 * Math.PI * t) / 3.5), eyeRScale: 1 + 0.15 * wave(t, 1.75) }) }),
  starstruck: face({ label: '(★_★)', eyeL: star(L), eyeR: star(R), mouth: mouth.open(), blush: 0.6,
    idle: (t) => { const s = 1 + 0.15 * wave(t, 1.4); return { ...hop(t, 1.4), eyeRot: 20 * wave(t, 1.4), eyeSx: s, eyeSy: s }; } }),
  smug: face({ label: '(¬_¬)', eyeL: flat(L), eyeR: flat(R), eyeL2: dot(L, 2, 4, 3.5), eyeR2: dot(R, 2, 4, 3.5), mouth: mouth.smirk(),
    idle: (t) => ({ ...breathe(t), rot: 3 * wave(t, 3), fx: 2 * wave(t, 3) }) }),
  error: face({ label: '(x_x)', eyeL: cross(L, 1), eyeR: cross(R, 1), eyeL2: cross(L, -1), eyeR2: cross(R, -1), mouth: mouth.wavy(), blush: 0.25,
    idle: (t) => ({ ...breathe(t), eyeRot: 45 * wave(t, 2.4), mouthSx: 1 - 0.2 * wave(t, 1.2) }) }),
  laughing: face({ label: '(≧▽≦)', eyeL: chevron(L, 1), eyeR: chevron(R, -1), mouth: mouth.open(), blush: 0.65,
    idle: (t) => ({ ...hop(t, 0.6, 2), mouthSy: 1 + 0.15 * wave(t, 0.6), eyeSx: 1 + 0.06 * wave(t, 0.6), eyeSy: 1 - 0.15 * wave(t, 0.6) }) }),
  worried: face({ label: "(°_°)'", eyeL: dot(L, 0, 0, 4.5), eyeR: dot(R, 0, 0, 4.5), brows: brow.worry(), mouth: mouth.wavy(), blush: 0.35, acc: ['sweat'],
    idle: (t) => ({ ...breathe(t), fx: 0.6 * Math.sin((2 * Math.PI * t) / 0.3) }) }),
  shy: face({ label: '(u_u)', eyeL: closed(L), eyeR: closed(R), mouth: mouth.tiny(), blush: 0.85,
    idle: (t) => ({ ...breathe(t), blush: 0.8 + 0.3 * wave(t, 2.4), rot: -3 * wave(t, 4), fy: 1.5 * wave(t, 4) }) }),
  cool: face({ label: '(▀_▀)', eyeL: flat(L), eyeR: flat(R), mouth: mouth.smirk(), blush: 0.3, acc: ['shades'], idle: (t) => ({ ...breathe(t), fy: 1.5 * wave(t, 1) }) }),
};

// The logo is a special pose: the engine blends towards the logo strokes and
// square body. Its face, used while turning away, is the logo's (>_ ) seen
// from the side. The cursor blink is applied by the engine while at rest.
export const EMOTIONS: Record<MascotEmotion, EmotionSpec> = {
  logo: { ...faces.flustered, kind: 'logo', label: '>_', acc: [], blush: 0, idle: () => ({}) },
  ...faces,
};
