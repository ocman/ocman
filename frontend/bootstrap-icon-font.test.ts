import { mkdtemp, readdir, readFile, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join, relative } from 'node:path';
import { resolveConfig } from 'vite';
import { expect, it } from 'vitest';
import { bootstrapIconFont } from './bootstrap-icon-font';

it('publishes one complete font set across concurrent builds and reuses it', async () => {
  const cache = await mkdtemp(join(tmpdir(), 'ocman-font-cache-'));
  try {
    async function resolveFontCSS() {
      const { resolve } = await resolveConfig({ configFile: false, plugins: [bootstrapIconFont(cache)] }, 'build');
      return resolve.alias.find(alias => alias.find === 'bootstrap-icons/font/bootstrap-icons.css')!.replacement;
    }
    const [stylesheet, concurrent] = await Promise.all([resolveFontCSS(), resolveFontCSS()]);
    expect(concurrent).toBe(stylesheet);
    expect(await readdir(cache)).toEqual([relative(cache, dirname(stylesheet))]);
    const css = await readFile(stylesheet, 'utf8');
    const fonts = [...css.matchAll(/url\("\.\/(bootstrap-icons-\d+\.woff2)\?no-inline"\)/g)];
    expect(fonts.length).toBeGreaterThan(1);
    await Promise.all(fonts.map(async ([, name]) => {
      expect((await readFile(join(dirname(stylesheet), name))).toString('ascii', 0, 4)).toBe('wOF2');
    }));
    const original = await stat(stylesheet);
    expect(await resolveFontCSS()).toBe(stylesheet);
    expect((await stat(stylesheet)).ino).toBe(original.ino);
  } finally {
    await rm(cache, { force: true, recursive: true });
  }
});
