// Geometry for the mascot. Every stroke is resampled to POINTS points so any
// eye, brow or mouth shape can morph into any other by plain interpolation.
export const POINTS = 24;

export type Pt = [number, number];
export type RGB = [number, number, number];

export interface BodyShape {
  rx: number;
  ry: number;
  /** Superellipse exponent: 2 is an ellipse, higher values approach a rounded square. */
  e: number;
  cy: number;
  /** Widens the bottom relative to the top. */
  widen: number;
  /** Flattens the lower half. */
  flatten: number;
  /** Border stroke width. */
  w: number;
}

export const lerp = (a: number, b: number, k: number) => a + (b - a) * k;
export const clamp = (v: number, lo = 0, hi = 1) => Math.min(hi, Math.max(lo, v));
export const seg = (u: number, a: number, b: number) => clamp((u - a) / (b - a));
/** Smootherstep: zero velocity and acceleration at both ends, so overlapping phases blend without jolts. */
export const ease = (k: number) => k * k * k * (k * (6 * k - 15) + 10);
export const bell = (k: number) => Math.sin(Math.PI * clamp(k)) ** 2;
/** 0 → 1 → 0 over one period. */
export const wave = (t: number, period: number) => (1 - Math.cos((2 * Math.PI * t) / period)) / 2;
export const rad = (deg: number) => (deg * Math.PI) / 180;
const sgnpow = (v: number, p: number) => Math.sign(v) * Math.abs(v) ** p;

export function resample(dense: Pt[]): Pt[] {
  const lens = [0];
  for (let i = 1; i < dense.length; i++) {
    lens.push(lens[i - 1] + Math.hypot(dense[i][0] - dense[i - 1][0], dense[i][1] - dense[i - 1][1]));
  }
  const total = lens[lens.length - 1];
  if (total === 0) return point(dense[0][0], dense[0][1]);
  const out: Pt[] = [];
  let i = 1;
  for (let j = 0; j < POINTS; j++) {
    const s = (total * j) / (POINTS - 1);
    while (i < dense.length - 1 && lens[i] < s) i++;
    const k = (s - lens[i - 1]) / (lens[i] - lens[i - 1] || 1);
    out.push([lerp(dense[i - 1][0], dense[i][0], k), lerp(dense[i - 1][1], dense[i][1], k)]);
  }
  return out;
}

export const poly = (...p: Pt[]) => resample(p);

/** Chained segments: [p0, p1] line, [p0, c, p1] quadratic or [p0, c1, c2, p1] cubic. */
export function bezier(...segments: Pt[][]): Pt[] {
  const dense: Pt[] = [];
  for (const s of segments) {
    for (let j = 0; j <= 40; j++) {
      const t = j / 40, u = 1 - t;
      let w: number[];
      if (s.length === 2) w = [u, t];
      else if (s.length === 3) w = [u * u, 2 * u * t, t * t];
      else w = [u * u * u, 3 * u * u * t, 3 * u * t * t, t * t * t];
      dense.push([w.reduce((acc, c, i) => acc + c * s[i][0], 0), w.reduce((acc, c, i) => acc + c * s[i][1], 0)]);
    }
  }
  return resample(dense);
}

export function circle(cx: number, cy: number, r: number): Pt[] {
  const dense: Pt[] = [];
  for (let j = 0; j <= 64; j++) {
    const a = -Math.PI / 2 + (2 * Math.PI * j) / 64;
    dense.push([cx + r * Math.cos(a), cy + r * Math.sin(a)]);
  }
  return resample(dense);
}

/** A collapsed stroke; with round caps it draws a dot of the stroke width. */
export const point = (x: number, y: number): Pt[] => Array.from({ length: POINTS }, () => [x, y]);

export const mixPts = (a: Pt[], b: Pt[], k: number): Pt[] => a.map((p, i) => [lerp(p[0], b[i][0], k), lerp(p[1], b[i][1], k)]);

export function hex(color: string): RGB {
  const v = parseInt(color.slice(1), 16);
  return [(v >> 16) & 255, (v >> 8) & 255, v & 255];
}
export const mixColor = (a: RGB, b: RGB, k: number): RGB => [lerp(a[0], b[0], k), lerp(a[1], b[1], k), lerp(a[2], b[2], k)];
export const rgb = (c: RGB) => `rgb(${c.map((v) => Math.round(v)).join(',')})`;

export function superellipse(p: BodyShape, n = 96): Pt[] {
  const pts: Pt[] = [];
  for (let i = 0; i < n; i++) {
    const t = (2 * Math.PI * i) / n;
    let x = p.rx * sgnpow(Math.cos(t), 2 / p.e);
    let y = p.ry * sgnpow(Math.sin(t), 2 / p.e);
    x *= 1 + p.widen * (y / p.ry);
    if (y > 0) y *= 1 - p.flatten;
    pts.push([64 + x, p.cy + y]);
  }
  return pts;
}

/** A smooth closed path through the points (Catmull-Rom as cubic Béziers). */
export function closedCurve(pts: Pt[]): string {
  const n = pts.length, f = (v: number) => v.toFixed(2);
  let d = `M${f(pts[0][0])} ${f(pts[0][1])}`;
  for (let i = 0; i < n; i++) {
    const p0 = pts[(i - 1 + n) % n], p1 = pts[i], p2 = pts[(i + 1) % n], p3 = pts[(i + 2) % n];
    d += ` C${f(p1[0] + (p2[0] - p0[0]) / 6)} ${f(p1[1] + (p2[1] - p0[1]) / 6)}`
      + ` ${f(p2[0] - (p3[0] - p1[0]) / 6)} ${f(p2[1] - (p3[1] - p1[1]) / 6)} ${f(p2[0])} ${f(p2[1])}`;
  }
  return `${d} Z`;
}

export const polyline = (pts: Pt[]) => `M${pts.map((p) => `${p[0].toFixed(2)} ${p[1].toFixed(2)}`).join(' L')}`;
