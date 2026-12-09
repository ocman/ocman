import { describe, expect, it } from 'vitest';
import { ACCESSORY_NAMES } from './accessories';
import { EMOTIONS, MASCOT_EMOTIONS, MOD_DEFAULTS, SLOT_NAMES } from './emotions';
import { POINTS } from './geometry';

describe('mascot emotions', () => {
  it('lists every defined emotion once, starting with the logo', () => {
    expect([...MASCOT_EMOTIONS].sort()).toEqual(Object.keys(EMOTIONS).sort());
    expect(MASCOT_EMOTIONS[0]).toBe('logo');
    expect(Object.isFrozen(MASCOT_EMOTIONS)).toBe(true);
  });

  it.each(MASCOT_EMOTIONS)('%s describes every slot with morphable points', (name) => {
    const e = EMOTIONS[name];
    expect(e.label).not.toBe('');
    for (const slot of SLOT_NAMES) {
      const s = e.slots[slot];
      expect(s.pts).toHaveLength(POINTS);
      for (const [x, y] of s.pts) expect(Number.isFinite(x) && Number.isFinite(y)).toBe(true);
      expect(s.w).toBeGreaterThanOrEqual(0);
      expect(s.color).toHaveLength(3);
    }
    for (const a of e.acc) expect(ACCESSORY_NAMES).toContain(a);
  });

  it.each(MASCOT_EMOTIONS)('%s idles with finite, known modifiers', (name) => {
    for (const t of [0, 0.37, 1.1, 2.9, 7.6]) {
      for (const [key, value] of Object.entries(EMOTIONS[name].idle(t))) {
        expect(Object.keys(MOD_DEFAULTS)).toContain(key);
        expect(Number.isFinite(value)).toBe(true);
      }
    }
  });

  it('keeps the logo still and marks it as the logo pose', () => {
    expect(EMOTIONS.logo.kind).toBe('logo');
    expect(EMOTIONS.logo.idle(1)).toEqual({});
    expect(EMOTIONS.happy.kind).toBe('face');
  });
});
