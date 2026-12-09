import { describe, expect, it } from 'vitest';
import {
  POINTS, bell, bezier, circle, clamp, closedCurve, ease, hex, lerp, mixColor, mixPts, point, poly, polyline, resample, rgb, seg, superellipse, wave,
} from './geometry';

describe('mascot geometry', () => {
  it('resamples any stroke to the same number of evenly spaced points', () => {
    const corner = poly([0, 0], [10, 0], [10, 10]);
    expect(corner).toHaveLength(POINTS);
    expect(corner[0]).toEqual([0, 0]);
    expect(corner[POINTS - 1]).toEqual([10, 10]);
    const pts = poly([0, 0], [4, 0], [23, 0]);
    const steps = pts.slice(1).map((p, i) => p[0] - pts[i][0]);
    for (const s of steps) expect(s).toBeCloseTo(23 / (POINTS - 1), 5);
  });

  it('collapses a zero-length stroke to a dot', () => {
    expect(resample([[3, 4], [3, 4]])).toEqual(point(3, 4));
    expect(point(1, 2)).toHaveLength(POINTS);
  });

  it('samples line, quadratic and cubic segments through their end points', () => {
    for (const s of [[[0, 0], [8, 0]], [[0, 0], [4, 8], [8, 0]], [[0, 0], [0, 8], [8, 8], [8, 0]]] as [number, number][][]) {
      const pts = bezier(s);
      expect(pts).toHaveLength(POINTS);
      expect(pts[0][0]).toBeCloseTo(0);
      expect(pts[POINTS - 1][0]).toBeCloseTo(8);
    }
    const peak = Math.min(...bezier([[0, 0], [4, -10], [8, 0]]).map((p) => p[1]));
    expect(peak).toBeCloseTo(-5, 0);
  });

  it('draws closed circles', () => {
    const pts = circle(0, 0, 5);
    expect(pts[0][0]).toBeCloseTo(pts[POINTS - 1][0]);
    expect(pts[0][1]).toBeCloseTo(-5);
    for (const [x, y] of pts) expect(Math.hypot(x, y)).toBeCloseTo(5, 0);
  });

  it('interpolates points and colors', () => {
    expect(mixPts([[0, 0]], [[10, 20]], 0.5)).toEqual([[5, 10]]);
    expect(hex('#a6e3a1')).toEqual([166, 227, 161]);
    expect(rgb(mixColor([0, 0, 0], [255, 100, 50], 0.5))).toBe('rgb(128,50,25)');
    expect(lerp(2, 4, 0.25)).toBe(2.5);
  });

  it('eases and schedules without overshooting', () => {
    expect(ease(0)).toBe(0);
    expect(ease(1)).toBe(1);
    expect(ease(0.5)).toBeCloseTo(0.5);
    expect(clamp(2)).toBe(1);
    expect(seg(0.5, 0, 0.25)).toBe(1);
    expect(seg(0.1, 0.2, 0.4)).toBe(0);
    expect(bell(0)).toBeCloseTo(0);
    expect(bell(0.5)).toBeCloseTo(1);
    expect(wave(0, 2)).toBeCloseTo(0);
    expect(wave(1, 2)).toBeCloseTo(1);
  });

  it('builds the body outline as a closed smooth path', () => {
    const body = { rx: 48, ry: 50, e: 3, cy: 68, widen: 0, flatten: 0, w: 6 };
    expect(Math.max(...superellipse(body, 32).map((p) => p[0]))).toBeCloseTo(64 + 48);
    const gumdrop = superellipse({ ...body, widen: 0.2, flatten: 0.1 }, 32);
    const width = (pts: typeof gumdrop, lower: boolean) => Math.max(...pts.filter((p) => (p[1] > 68) === lower).map((p) => Math.abs(p[0] - 64)));
    expect(width(gumdrop, true)).toBeGreaterThan(width(gumdrop, false));
    expect(Math.max(...gumdrop.map((p) => p[1]))).toBeLessThan(68 + 50);
    const pts = gumdrop;
    expect(pts).toHaveLength(32);
    const d = closedCurve(pts);
    expect(d.startsWith('M')).toBe(true);
    expect(d.endsWith('Z')).toBe(true);
    expect(d.match(/C/g)).toHaveLength(32);
    expect(polyline([[1, 2], [3, 4]])).toBe('M1.00 2.00 L3.00 4.00');
  });
});
