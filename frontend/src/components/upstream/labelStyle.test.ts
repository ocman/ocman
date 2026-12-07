import { describe, expect, it } from 'vitest';
import { normalizeHex, relativeLuminance, styleForLabel } from './labelStyle';

describe('normalizeHex', () => {
  it.each([
    ['fef2c0', 'fef2c0'],
    ['#fef2c0', 'fef2c0'],
    ['FEF2C0', 'fef2c0'],
    ['abc', 'aabbcc'],
    ['#abc', 'aabbcc'],
  ])('normalises %s → %s', (input, want) => {
    expect(normalizeHex(input)).toBe(want);
  });

  it.each(['', 'xyz', '12345', '12345g', 'rgb(1,2,3)'])(
    'returns null for invalid input %s',
    (input) => {
      expect(normalizeHex(input)).toBeNull();
    },
  );
});

describe('relativeLuminance', () => {

  it('returns roughly 0.5 for mid-grey', () => {
    // sRGB 808080 is perceptually mid; linear-light luminance is ~0.216
    // (so under the 0.5 cutoff — gets white text, which is desired).
    expect(relativeLuminance('808080')).toBeGreaterThan(0.15);
    expect(relativeLuminance('808080')).toBeLessThan(0.30);
  });

});

describe('styleForLabel', () => {
  it('returns undefined when color is empty/null', () => {
    expect(styleForLabel(undefined)).toBeUndefined();
    expect(styleForLabel(null)).toBeUndefined();
    expect(styleForLabel('')).toBeUndefined();
    expect(styleForLabel('not-a-color')).toBeUndefined();
  });

  it('picks dark text on a light background (e.g. pale yellow)', () => {
    const style = styleForLabel('fef2c0');
    expect(style?.backgroundColor).toBe('#fef2c0');
    // Dark text token (Catppuccin --crust).
    expect(style?.color).toBe('#1e1e2e');
  });

  it('handles a leading hash and uppercase', () => {
    const style = styleForLabel('#1D76DB');
    expect(style?.backgroundColor).toBe('#1d76db');
    expect(style?.color).toBe('#ffffff');
  });

});
