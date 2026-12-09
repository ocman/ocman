// Blends any mascot emotion (or the logo) into any other and renders it as SVG.
// Parts move on overlapping schedules: the body first, the mouth leading and the
// eyes squinting through their change. Transitions to or from the logo turn the
// head, so the second eye appears from behind the edge.
import { ACCESSORIES, ACCESSORY_NAMES, svgEl, type AccessoryName, type AccessoryUpdate } from './accessories';
import { EMOTIONS, MOD_DEFAULTS, SLOT_NAMES, type MascotEmotion, type Mods, type Slot, type SlotName } from './emotions';
import { bell, clamp, closedCurve, ease, lerp, mixColor, mixPts, poly, polyline, rad, rgb, seg, superellipse, type BodyShape, type Pt } from './geometry';

const LOGO_BODY: BodyShape = { rx: 58.7, ry: 58.7, e: 5.5, cy: 64, widen: 0, flatten: 0, w: 6.7 };
const GUM_BODY: BodyShape = { rx: 48, ry: 50, e: 3, cy: 68, widen: 0.2, flatten: 0.1, w: 6 };
const FACE = { x: 64, y: 74, s: 0.9, r: 52 };
/** How far the logo's face is turned away, in degrees. */
const PHI0 = 38;
const LOGO_STROKES: Partial<Record<SlotName, Pt[]>> = { eyeL: poly([29.3, 45.3], [50.7, 64], [29.3, 82.7]), mouth: poly([58.7, 82.7], [98.7, 82.7]) };
const SLOT_X: Record<SlotName, number> = { eyeL: -22, eyeL2: -22, browL: -22, eyeR: 22, eyeR2: 22, browR: 22, mouth: 0 };
const isEye = (k: SlotName) => k.startsWith('eye');

type Part = 'logo' | 'body' | 'phi' | 'mouth' | 'eyes' | 'brows' | 'blush' | 'accIn' | 'accOut';
type Kind = 'face' | 'fromLogo' | 'toLogo';
const TIMING: Record<Kind, Record<Part, [number, number]>> = {
  face: { logo: [0, 1], body: [0, 0.7], phi: [0, 1], mouth: [0, 0.75], eyes: [0.15, 1], brows: [0.1, 0.9], blush: [0, 1], accIn: [0.5, 1], accOut: [0, 0.4] },
  fromLogo: { logo: [0, 0.4], body: [0, 0.45], phi: [0.3, 0.85], mouth: [0.2, 0.6], eyes: [0.45, 1], brows: [0.6, 1], blush: [0.5, 1], accIn: [0.7, 1], accOut: [0, 0.3] },
  toLogo: { eyes: [0, 0.45], mouth: [0.1, 0.5], brows: [0, 0.3], accOut: [0, 0.3], accIn: [0.7, 1], blush: [0, 0.4], phi: [0.15, 0.65], logo: [0.55, 1], body: [0.5, 1] },
};
const DURATION: Record<Kind, number> = { face: 0.65, fromLogo: 1.5, toLogo: 1.3 };
/** After a retarget, the last drawn motion blends into the new transition over this fraction of it. */
const CARRY = 0.35;
/** Fixed accessory clock under reduced motion: every accessory is visible at this moment. */
const ACCESSORY_REST = 0.9;

interface Pose {
  logo: number;
  body: BodyShape;
  phi: number;
  slots: Record<SlotName, Slot>;
  blush: number;
  acc: Record<AccessoryName, number>;
}

interface Transition { from: Pose; to: Pose; fromName: MascotEmotion; kind: Kind; start: number; dur: number; resolve(): void }
type Progress = Record<Part, number> & { u: number; rawBody: number; rawPhi: number };

export function poseOf(name: MascotEmotion): Pose {
  const e = EMOTIONS[name];
  const isLogo = e.kind === 'logo';
  const slots = {} as Record<SlotName, Slot>;
  for (const k of SLOT_NAMES) slots[k] = { ...e.slots[k], pts: e.slots[k].pts.map((p) => [...p] as Pt), color: [...e.slots[k].color] };
  const acc = {} as Record<AccessoryName, number>;
  for (const a of ACCESSORY_NAMES) acc[a] = e.acc.includes(a) ? 1 : 0;
  return { logo: isLogo ? 1 : 0, body: { ...(isLogo ? LOGO_BODY : GUM_BODY) }, phi: isLogo ? PHI0 : 0, slots, blush: e.blush, acc };
}

function lerpPose(a: Pose, b: Pose, k: Progress): Pose {
  const slots = {} as Record<SlotName, Slot>;
  for (const name of SLOT_NAMES) {
    const part = isEye(name) ? k.eyes : name === 'mouth' ? k.mouth : k.brows;
    const s = a.slots[name], t = b.slots[name];
    slots[name] = { pts: mixPts(s.pts, t.pts, part), w: lerp(s.w, t.w, part), fill: lerp(s.fill, t.fill, part), op: lerp(s.op, t.op, part), color: mixColor(s.color, t.color, part) };
  }
  const body = {} as BodyShape;
  for (const key of Object.keys(a.body) as (keyof BodyShape)[]) body[key] = lerp(a.body[key], b.body[key], k.body);
  const acc = {} as Record<AccessoryName, number>;
  for (const n of ACCESSORY_NAMES) acc[n] = lerp(a.acc[n], b.acc[n], b.acc[n] > a.acc[n] ? k.accIn : k.accOut);
  return { logo: lerp(a.logo, b.logo, k.logo), body, phi: lerp(a.phi, b.phi, k.phi), slots, blush: lerp(a.blush, b.blush, k.blush), acc };
}

function mixMods(a: Partial<Mods>, b: Partial<Mods>, k: number): Mods {
  const out = { ...MOD_DEFAULTS };
  for (const key of Object.keys(MOD_DEFAULTS) as (keyof Mods)[]) out[key] = lerp(a[key] ?? MOD_DEFAULTS[key], b[key] ?? MOD_DEFAULTS[key], k);
  return out;
}

/** Where a feature centred at local x = fx lands on a head turned by phi degrees. */
function project(fx: number, phi: number) {
  const a = Math.asin((fx * FACE.s) / FACE.r) + rad(phi);
  return { cx: FACE.x + FACE.r * Math.sin(a), squeeze: Math.max(0.05, Math.cos(a)), facing: clamp((Math.cos(a) - 0.58) / 0.25) };
}

interface Dom {
  body: SVGGElement;
  head: SVGPathElement;
  shine: SVGEllipseElement;
  face: SVGGElement;
  blush: SVGGElement;
  cheeks: SVGEllipseElement[];
  paths: Record<SlotName, SVGPathElement>;
  acc: Record<AccessoryName, { g: SVGGElement; update: AccessoryUpdate }>;
  grad: SVGLinearGradientElement;
}

let nextId = 0;

export interface MascotEngineOptions {
  emotion?: MascotEmotion;
  /** Disable idle motion and halve transition times. */
  reducedMotion?: boolean;
}

export class MascotEngine {
  readonly svg: SVGSVGElement;
  private target: MascotEmotion;
  private pose: Pose;
  private tr: Transition | null = null;
  private time = 0;
  /** The motion modifiers of the last drawn frame, and those carried into a retargeted transition. */
  private lastMods: Mods = { ...MOD_DEFAULTS };
  private carry: Mods | null = null;
  private readonly reduced: boolean;
  private readonly dom: Dom;

  constructor(opts: MascotEngineOptions = {}) {
    this.target = opts.emotion ?? 'logo';
    this.pose = poseOf(this.target);
    this.reduced = opts.reducedMotion ?? false;
    const id = `oc-mascot-${nextId++}`;
    const svg = svgEl('svg', { viewBox: '-8 -8 144 144', width: '100%', height: '100%' });
    svg.innerHTML = `<defs>
      <linearGradient id="${id}-bg" x1="10" y1="10" x2="118" y2="118" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#1e1e2e"/><stop offset="1" stop-color="#313244"/></linearGradient>
      <linearGradient id="${id}-ring" x1="10" y1="10" x2="118" y2="118" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#89b4fa"/><stop offset=".33" stop-color="#cba6f7"/><stop offset=".66" stop-color="#f38ba8"/><stop offset="1" stop-color="#fab387"/></linearGradient>
      <linearGradient id="${id}-txt" y1="0" y2="0" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="#89dceb"/><stop offset=".5" stop-color="#89b4fa"/><stop offset="1" stop-color="#cba6f7"/></linearGradient>
      <clipPath id="${id}-clip"><use href="#${id}-head"/></clipPath></defs>`;
    const body = svgEl('g', {}, svg);
    const head = svgEl('path', { id: `${id}-head`, fill: `url(#${id}-bg)`, stroke: `url(#${id}-ring)`, 'stroke-linejoin': 'round' }, body);
    const clip = svgEl('g', { 'clip-path': `url(#${id}-clip)` }, body);
    const shine = svgEl('ellipse', { rx: 11, ry: 5.5, fill: '#fff' }, clip);
    const face = svgEl('g', {}, clip);
    const blush = svgEl('g', { fill: '#f38ba8' }, face);
    const cheeks = [svgEl('ellipse', { ry: 4.5 }, blush), svgEl('ellipse', { ry: 4.5 }, blush)];
    const strokes = svgEl('g', { 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }, face);
    const paths = {} as Record<SlotName, SVGPathElement>;
    for (const k of SLOT_NAMES) paths[k] = svgEl('path', { 'data-part': k }, strokes);
    paths.mouth.setAttribute('stroke', `url(#${id}-txt)`);
    const accRoot = svgEl('g', { transform: `translate(${FACE.x} ${FACE.y}) scale(${FACE.s})` }, face);
    const acc = {} as Dom['acc'];
    for (const name of ACCESSORY_NAMES) {
      const g = svgEl('g', { 'data-accessory': name }, accRoot);
      acc[name] = { g, update: ACCESSORIES[name](g) };
    }
    this.svg = svg;
    this.dom = { body, head, shine, face, blush, cheeks, paths, acc, grad: svg.querySelector(`#${id}-txt`) as SVGLinearGradientElement };
    this.render(0);
  }

  get emotion(): MascotEmotion {
    return this.target;
  }

  /** Whether frames change over time: always with idle motion, otherwise only during a transition. */
  get animating(): boolean {
    return !this.reduced || this.tr !== null;
  }

  /**
   * Animate from the current on-screen state to `name`, starting at `at` seconds on the render
   * clock (default: the last rendered frame). Resolves when it settles or is superseded.
   */
  set(name: MascotEmotion, opts: { duration?: number; at?: number } = {}): Promise<void> {
    if (name === this.target) return Promise.resolve();
    const from = this.currentPose();
    const to = poseOf(name);
    const kind: Kind = from.logo > 0.5 && to.logo < 0.5 ? 'fromLogo' : to.logo > 0.5 && from.logo < 0.5 ? 'toLogo' : 'face';
    const dur = (opts.duration ?? DURATION[kind]) * (this.reduced ? 0.5 : 1);
    this.tr?.resolve();
    // Squint, squash and idle offsets are draw-time motion, not pose; keep the drawn values continuous too.
    this.carry = { ...this.lastMods };
    return new Promise((resolve) => {
      this.tr = { from, to, fromName: this.target, kind, start: opts.at ?? this.time, dur, resolve };
      this.target = name;
    });
  }

  /** Draw the frame at `t` seconds. Transitions start at the time of the last rendered frame. */
  render(t: number): void {
    this.time = t;
    const k = this.progress();
    const pose = this.currentPose(k);
    const idle = (name: MascotEmotion) => (this.reduced ? {} : EMOTIONS[name].idle(t));
    const tr = this.tr;
    let mods = mixMods(idle(tr ? tr.fromName : this.target), idle(this.target), k ? ease(k.u) : 1);
    if (tr && k) {
      const squash = bell(k.rawBody) * (tr.kind === 'face' ? 0.5 : 1), twist = tr.kind === 'face' ? 0 : bell(k.rawPhi);
      mods = { ...mods, sx: mods.sx + 0.05 * squash - 0.03 * twist, sy: mods.sy - 0.06 * squash + 0.015 * twist, eyeSy: mods.eyeSy * (1 - 0.8 * Math.sin(Math.PI * k.eyes)) };
    } else if (this.target === 'logo' && !this.reduced) {
      mods.mouthOp = t % 1.1 < 0.7 ? 1 : 0; // terminal cursor blink
    }
    if (this.carry) {
      const f = k ? ease(seg(k.u, 0, CARRY)) : 1;
      mods = mixMods(this.carry, mods, f);
      if (f >= 1) this.carry = null;
    }
    this.lastMods = mods;
    this.draw(pose, mods, t);
    if (tr && k && k.u >= 1) {
      this.pose = tr.to;
      this.tr = null;
      tr.resolve();
    }
  }

  private progress(): Progress | null {
    if (!this.tr) return null;
    const u = clamp((this.time - this.tr.start) / this.tr.dur);
    const timing = TIMING[this.tr.kind];
    const k = { u, rawBody: seg(u, ...timing.body), rawPhi: seg(u, ...timing.phi) } as Progress;
    for (const part of Object.keys(timing) as Part[]) k[part] = ease(seg(u, ...timing[part]));
    return k;
  }

  private currentPose(k = this.progress()): Pose {
    return this.tr && k ? lerpPose(this.tr.from, this.tr.to, k) : this.pose;
  }

  private draw(pose: Pose, m: Mods, t: number) {
    const d = this.dom, logo = pose.logo, live = 1 - logo;
    const attr = (e: Element, a: Record<string, string | number>) => { for (const [key, v] of Object.entries(a)) e.setAttribute(key, String(v)); };
    attr(d.head, { d: closedCurve(superellipse(pose.body)), 'stroke-width': pose.body.w });
    attr(d.body, { transform: `translate(64 ${116 + m.ty}) scale(${m.sx} ${m.sy}) translate(-64 -116)` });
    attr(d.face, { transform: `translate(${m.fx} ${m.fy}) rotate(${m.rot} 64 74)` });

    const shineX = FACE.x + FACE.r * Math.sin(Math.asin(-24 / FACE.r) + rad(pose.phi) * 0.6);
    attr(d.shine, { cx: shineX, cy: 40, transform: `rotate(-35 ${shineX} 40)`, opacity: 0.12 * live });
    [-36, 36].forEach((x, i) => {
      const p = project(x, pose.phi);
      attr(d.cheeks[i], { cx: p.cx, cy: FACE.y + 14 * FACE.s, rx: 7.2 * p.squeeze });
    });
    attr(d.blush, { opacity: clamp(pose.blush * m.blush) * live * clamp(1 - (pose.phi / PHI0) * 1.4) });

    for (const k of SLOT_NAMES) this.drawSlot(k, pose, m);

    for (const name of ACCESSORY_NAMES) {
      const a = d.acc[name], op = pose.acc[name] * live;
      attr(a.g, { opacity: op });
      a.g.style.display = op > 0.001 ? '' : 'none';
      if (op > 0.001) a.update(this.reduced ? ACCESSORY_REST : t);
    }
  }

  private drawSlot(k: SlotName, pose: Pose, m: Mods) {
    const s = pose.slots[k], fx = SLOT_X[k], eye = isEye(k), isMouth = k === 'mouth';
    const cy = isMouth ? 20 : eye ? 0 : -14;
    let sx = 1, sy = 1, rot = 0, tx = 0, ty = 0;
    if (eye) {
      const extra = k.startsWith('eyeR') ? m.eyeRScale : 1;
      sx = m.eyeSx * extra; sy = m.eyeSy * extra; rot = rad(m.eyeRot); tx = m.eyeTx + (k.startsWith('eyeL') ? m.eyeLTx : 0); ty = m.eyeTy;
    } else if (isMouth) {
      sx = m.mouthSx; sy = m.mouthSy; ty = m.mouthTy;
    }
    const p = project(fx, pose.phi), cos = Math.cos(rot), sin = Math.sin(rot);
    let pts: Pt[] = s.pts.map(([x, y]) => {
      const lx = (x - fx) * sx, ly = (y - cy) * sy;
      return [p.cx + (lx * cos - ly * sin + tx) * FACE.s * p.squeeze, FACE.y + (cy + lx * sin + ly * cos + ty) * FACE.s];
    });
    let w = s.w * FACE.s, op = s.op * p.facing;
    const logoStroke = LOGO_STROKES[k];
    if (logoStroke) {
      pts = mixPts(pts, logoStroke, pose.logo); w = lerp(w, 8, pose.logo); op = lerp(op, 1, pose.logo);
    } else op *= 1 - pose.logo;
    if (k.startsWith('eyeR')) op *= m.eyeROp;
    if (isMouth) op *= m.mouthOp;
    const path = this.dom.paths[k];
    path.setAttribute('d', polyline(pts));
    path.setAttribute('stroke-width', String(Math.max(0.01, w)));
    path.setAttribute('opacity', String(clamp(op)));
    if (!isMouth) path.setAttribute('stroke', rgb(s.color));
    path.setAttribute('fill', isMouth ? '#f38ba8' : rgb(s.color));
    path.setAttribute('fill-opacity', String(clamp(s.fill * (1 - pose.logo))));
    if (isMouth) {
      const xs = pts.map((q) => q[0]);
      this.dom.grad.setAttribute('x1', String(Math.min(...xs) - 2));
      this.dom.grad.setAttribute('x2', String(Math.max(...xs) + 2));
    }
  }
}
