import { describe, it, expect, vi } from 'vitest';
import { parseAnsi, hasStyle } from './ansi';

describe('parseAnsi', () => {
  it('returns a single plain segment for input without escapes', () => {
    expect(parseAnsi('hello world')).toEqual([{ text: 'hello world' }]);
  });

  it('returns an empty list for empty input', () => {
    expect(parseAnsi('')).toEqual([]);
  });

  it('parses a basic foreground color', () => {
    const segs = parseAnsi('\x1b[31mred\x1b[0m');
    expect(segs).toHaveLength(1);
    expect(segs[0].text).toBe('red');
    expect(segs[0].fg).toBe('red');
  });

  it('parses a bright foreground color (90-97)', () => {
    const segs = parseAnsi('\x1b[92mbright green\x1b[0m');
    expect(segs[0].fg).toBe('green');
  });

  it('parses bold and underline modifiers', () => {
    const segs = parseAnsi('\x1b[1mbold\x1b[0m \x1b[4munderline\x1b[0m');
    expect(segs).toEqual([
      { text: 'bold', bold: true },
      { text: ' ' },
      { text: 'underline', underline: true },
    ]);
  });

  it('treats bare \\x1b[m as a reset', () => {
    const segs = parseAnsi('\x1b[31mred\x1b[mplain');
    expect(segs).toEqual([
      { text: 'red', fg: 'red' },
      { text: 'plain' },
    ]);
  });

  it('handles 256-color foreground escapes', () => {
    // Color index 196 is in the red range of the 6-cube.
    const segs = parseAnsi('\x1b[38;5;196mred256\x1b[0m');
    expect(segs[0].fg).toBe('red');
  });

  it('handles truecolor foreground escapes', () => {
    const segs = parseAnsi('\x1b[38;2;255;0;0mtrue\x1b[0m');
    expect(segs[0].fg).toBe('red');
  });

  it('strips non-SGR CSI sequences (cursor moves, erase)', () => {
    const segs = parseAnsi('before\x1b[2K\x1b[Aafter');
    expect(segs).toEqual([{ text: 'beforeafter' }]);
  });

  it('strips OSC sequences (titles)', () => {
    const segs = parseAnsi('foo\x1b]0;my title\x07bar');
    expect(segs).toEqual([{ text: 'foobar' }]);
  });

  it('handles the terraform-style warning sample', () => {
    // Real-world fragment from `terraform validate`.
    const sample = '\x1b[33m│\x1b[0m \x1b[0m\x1b[1m\x1b[33mWarning: \x1b[0m\x1b[0m\x1b[1mDeprecated Resource\x1b[0m';
    const segs = parseAnsi(sample);
    const text = segs.map((s) => s.text).join('');
    expect(text).toBe('│ Warning: Deprecated Resource');
    // Verify "Warning: " is bold yellow.
    const warning = segs.find((s) => s.text === 'Warning: ');
    expect(warning).toMatchObject({ bold: true, fg: 'yellow' });
    // Verify "Deprecated Resource" is bold without color.
    const deprecated = segs.find((s) => s.text === 'Deprecated Resource');
    expect(deprecated).toMatchObject({ bold: true });
    expect(deprecated?.fg).toBeUndefined();
  });

  it('does not infinite-loop on a lone ESC', () => {
    const segs = parseAnsi('foo\x1bbar');
    expect(segs.map((s) => s.text).join('')).toBe('foobar');
  });

  it('handles unknown SGR codes gracefully', () => {
    // Code 7 (reverse) is not modeled — should be silently ignored.
    const segs = parseAnsi('\x1b[7mreversed\x1b[0m');
    expect(segs[0].text).toBe('reversed');
  });

  it('keeps background colors separate from foreground', () => {
    const segs = parseAnsi('\x1b[41;37mwarn\x1b[0m');
    expect(segs[0]).toMatchObject({ fg: 'white', bg: 'red' });
  });

  it('strips mixed CSI, OSC, charset and lone escapes in one input', () => {
    const input = '\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x07 \x1b[31mred\x1b(B\x1b[m plain\x1b!';
    expect(parseAnsi(input)).toEqual([
      { text: 'link ' },
      { text: 'red', fg: 'red' },
      { text: ' plain!' },
    ]);
  });

  it('drops only the ESC of an unterminated OSC and still parses what follows', () => {
    expect(parseAnsi('a\x1b]0;title\x1b[31mred')).toEqual([
      { text: 'a]0;title' },
      { text: 'red', fg: 'red' },
    ]);
  });

  it('drops only the ESC of an unterminated CSI', () => {
    expect(parseAnsi('a\x1b[31')).toEqual([{ text: 'a[31' }]);
  });

  it('keeps no match position between calls', () => {
    const input = 'x\x1b[31mred\x1b(B\x1b]0;t\x07';
    const first = parseAnsi(input);
    parseAnsi('\x1b[1m');
    expect(parseAnsi(input)).toEqual(first);
  });

  it.each([
    ['OSC hyperlinks', '\x1b]8;;https://example.com\x07link\x1b]8;;\x07\n'],
    ['charset resets', 'text\x1b(B\n'],
    ['unterminated OSC', '\x1b]0;title\n'],
    ['lone ESC', 'text\x1b\n'],
  ])('matches only at each escape, never searching ahead: %s', (_name, line) => {
    // Count the positions each match may start from rather than time it: an
    // unanchored regex can try every remaining character at every escape.
    const input = line.repeat(500);
    const escapes = input.split('\x1b').length - 1;
    const exec = RegExp.prototype.exec;
    let positions = 0;
    const spy = vi.spyOn(RegExp.prototype, 'exec').mockImplementation(function (this: RegExp, text: string) {
      positions += this.sticky ? 1 : text.length;
      return exec.call(this, text);
    });
    try {
      parseAnsi(input);
    } finally {
      spy.mockRestore();
    }
    expect(positions).toBeGreaterThan(0);
    expect(positions).toBeLessThanOrEqual(escapes * 3);
  });
});

describe('hasStyle', () => {

  it('is false for an unstyled segment', () => {
    expect(hasStyle({ text: 'x' })).toBe(false);
  });
});
