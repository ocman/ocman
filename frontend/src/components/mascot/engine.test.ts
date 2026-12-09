// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { MASCOT_EMOTIONS } from './emotions';
import { MascotEngine } from './engine';

const part = (e: MascotEngine, name: string) => e.svg.querySelector(`[data-part="${name}"]`) as SVGPathElement;
const head = (e: MascotEngine) => e.svg.querySelector('path[id$="-head"]')!.getAttribute('d');
const accessory = (e: MascotEngine, name: string) => e.svg.querySelector(`[data-accessory="${name}"]`) as SVGGElement;
const numbers = (e: MascotEngine) => [...e.svg.querySelectorAll('*')].flatMap((el) => [...el.attributes].map((a) => a.value))
  .flatMap((v) => v.match(/-?\d*\.?\d+(?:e-?\d+)?|NaN|Infinity/g) ?? []);

describe('MascotEngine', () => {
  it('starts as the logo with the second eye hidden', () => {
    const e = new MascotEngine();
    expect(e.emotion).toBe('logo');
    expect(e.svg.getAttribute('viewBox')).toBe('-8 -8 144 144');
    expect(part(e, 'eyeR').getAttribute('opacity')).toBe('0');
    expect(part(e, 'eyeL').getAttribute('stroke-width')).toBe('8');
  });

  it('animates to the target and resolves once settled', async () => {
    const e = new MascotEngine({ emotion: 'logo' });
    const logoHead = head(e);
    let settled = false;
    const done = e.set('happy').then(() => { settled = true; });
    expect(e.emotion).toBe('happy');
    e.render(0.75);
    await Promise.resolve();
    expect(settled).toBe(false);
    expect(head(e)).not.toBe(logoHead);
    e.render(1.6);
    await done;
    expect(settled).toBe(true);
    expect(Number(part(e, 'eyeR').getAttribute('opacity'))).toBeGreaterThan(0.99);
  });

  it('continues from the on-screen state when retargeted mid-change', async () => {
    const e = new MascotEngine({ emotion: 'happy' });
    const first = e.set('sad');
    e.render(0.3);
    const before = part(e, 'mouth').getAttribute('d');
    const second = e.set('love');
    await first;
    e.render(0.3);
    expect(part(e, 'mouth').getAttribute('d')).toBe(before);
    e.render(2);
    await second;
    expect(e.emotion).toBe('love');
    expect(part(e, 'eyeL').getAttribute('fill-opacity')).toBe('1');
  });

  it('keeps the drawn squint and squash when retargeted mid-change', () => {
    const e = new MascotEngine({ emotion: 'happy' });
    void e.set('sad');
    e.render(0.374); // eyes near their deepest squint
    const body = e.svg.querySelector('g')!;
    const before = { eye: part(e, 'eyeL').getAttribute('d'), body: body.getAttribute('transform') };
    void e.set('love');
    e.render(0.374);
    expect(part(e, 'eyeL').getAttribute('d')).toBe(before.eye);
    expect(body.getAttribute('transform')).toBe(before.body);
  });

  it('can start a change at an explicit time', () => {
    const e = new MascotEngine({ emotion: 'happy' });
    void e.set('sad', { at: 10 });
    e.render(10.1);
    expect(e.animating).toBe(true);
    expect(part(e, 'mouth').getAttribute('d')).not.toBe(new MascotEngine({ emotion: 'sad' }).svg.querySelector('[data-part="mouth"]')!.getAttribute('d'));
  });

  it('ignores a request for the current emotion', async () => {
    const e = new MascotEngine({ emotion: 'sad' });
    await e.set('sad');
    expect(e.emotion).toBe('sad');
  });

  it('turns back into the logo', async () => {
    const logo = new MascotEngine();
    const e = new MascotEngine({ emotion: 'cool' });
    const done = e.set('logo');
    e.render(5);
    await done;
    expect(head(e)).toBe(head(logo));
    expect(accessory(e, 'shades').style.display).toBe('none');
  });

  it('shows accessories only for emotions that have them', () => {
    const e = new MascotEngine({ emotion: 'crying' });
    expect(accessory(e, 'tears').style.display).toBe('');
    expect(accessory(e, 'zzz').style.display).toBe('none');
    for (const name of ['sweat', 'zzz', 'think', 'shades'] as const) {
      const other = new MascotEngine({ emotion: ({ sweat: 'worried', zzz: 'sleepy', think: 'thinking', shades: 'cool' } as const)[name] });
      other.render(1.3);
      expect(accessory(other, name).getAttribute('opacity')).toBe('1');
    }
  });

  it('blinks the logo cursor while at rest', () => {
    const e = new MascotEngine();
    e.render(0.2);
    expect(part(e, 'mouth').getAttribute('opacity')).toBe('1');
    e.render(0.9);
    expect(part(e, 'mouth').getAttribute('opacity')).toBe('0');
  });

  it('holds still and changes faster under reduced motion', async () => {
    const e = new MascotEngine({ emotion: 'happy', reducedMotion: true });
    e.render(0.3);
    const still = head(e);
    e.render(0.6);
    expect(head(e)).toBe(still);
    const done = e.set('sad');
    e.render(0.6 + 0.33);
    await done;
    expect(e.emotion).toBe('sad');
    expect(e.animating).toBe(false);
  });

  it('holds accessories in a fixed visible pose under reduced motion', () => {
    for (const [emotion, name] of [['crying', 'tears'], ['sleepy', 'zzz'], ['worried', 'sweat'], ['thinking', 'think'], ['cool', 'shades']] as const) {
      const e = new MascotEngine({ emotion, reducedMotion: true });
      const snapshot = () => accessory(e, name).innerHTML;
      e.render(1);
      const first = snapshot();
      e.render(2.3);
      expect(snapshot(), name).toBe(first);
      expect(accessory(e, name).getAttribute('opacity')).toBe('1');
    }
  });

  it('only needs frames while moving', () => {
    expect(new MascotEngine({ emotion: 'happy' }).animating).toBe(true);
    const still = new MascotEngine({ emotion: 'happy', reducedMotion: true });
    expect(still.animating).toBe(false);
    void still.set('sad');
    expect(still.animating).toBe(true);
  });

  it('draws only finite values for every possible change', () => {
    for (const from of MASCOT_EMOTIONS) {
      for (const to of MASCOT_EMOTIONS) {
        const e = new MascotEngine({ emotion: from });
        void e.set(to);
        for (const t of [0.1, 0.45, 0.9, 2]) {
          e.render(t);
          const bad = numbers(e).filter((n) => !Number.isFinite(Number(n)));
          expect(bad, `${from} -> ${to} at ${t}s`).toEqual([]);
        }
      }
    }
  });
});
