import { createRequire } from 'node:module';
import { createHash } from 'node:crypto';
import { access, mkdir, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { constants } from 'node:fs';
import { dirname, join } from 'node:path';
import subsetFont from 'subset-font';
import type { Plugin } from 'vite';

const require = createRequire(import.meta.url);
const stylesheet = 'bootstrap-icons/font/bootstrap-icons.css';
const subsettingVersion = require('subset-font/package.json').version as string;
const startupIcons = `activity arrow-clockwise bar-chart bookmark box-seam chat-left-text check check-circle
  chevron-down chevron-left chevron-right circle clock clock-history collection exclamation-circle
  folder folder2 funnel gear house inbox layout-sidebar layout-sidebar-reverse list paperclip
  pin-angle pin-angle-fill plus plus-lg puzzle search send speedometer2 stop-circle three-dots
  volume-up x x-lg`.split(/\s+/);

// Keep the full set of Bootstrap names (plugins can use any of them), but
// let the browser fetch only the font slices for the glyphs it renders.
export function bootstrapIconFont(): Plugin {
  return {
    name: 'ocman-bootstrap-icon-font',
    apply: 'build',
    async config() {
      const source = require.resolve(stylesheet);
      const cache = join(import.meta.dirname, 'node_modules', '.cache', 'ocman-bootstrap-icons');
      await mkdir(cache, { recursive: true });
      const [css, font, names] = await Promise.all([
        readFile(source, 'utf8'),
        readFile(join(dirname(source), 'fonts', 'bootstrap-icons.woff2')),
        readFile(require.resolve('bootstrap-icons/font/bootstrap-icons.json'), 'utf8'),
      ]);
      const byName = JSON.parse(names) as Record<string, number>;
      const startup = startupIcons.flatMap(name => Object.hasOwn(byName, name) ? [byName[name]] : []);
      const glyphs = Object.values(byName).filter(point => !startup.includes(point)).sort((a, b) => a - b);
      const groups: number[][] = [startup];
      for (let i = 0; i < glyphs.length; i += 64) groups.push(glyphs.slice(i, i + 64));
      const faces = groups.map((points, i) =>
        `@font-face { font-display: block; font-family: "bootstrap-icons"; src: url("./bootstrap-icons-${i}.woff2?no-inline") format("woff2"); unicode-range: ${points.map(point => `U+${point.toString(16)}`).join(',')}; }`);
      const outputCSS = css.replace(/@font-face\s*\{[^}]*\}/, faces.join('\n'));
      const key = createHash('sha256').update(outputCSS).update(font).update(subsettingVersion).digest('hex');
      const target = join(cache, key);
      const output = join(target, 'bootstrap-icons.css');
      if (!await access(output, constants.R_OK).then(() => true, () => false)) {
        // Publish the CSS and all its relative font URLs as one immutable set.
        const staging = await mkdtemp(join(cache, 'stage-'));
        try {
          for (const [i, points] of groups.entries()) {
            const subset = await subsetFont(font, String.fromCodePoint(...points), { targetFormat: 'woff2' });
            await writeFile(join(staging, `bootstrap-icons-${i}.woff2`), subset);
          }
          await writeFile(join(staging, 'bootstrap-icons.css'), outputCSS);
          try {
            await rename(staging, target);
          } catch (error) {
            const code = (error as NodeJS.ErrnoException).code;
            if (code !== 'EEXIST' && code !== 'ENOTEMPTY') throw error;
            await access(output, constants.R_OK); // Another build published the same set first.
          }
        } finally {
          await rm(staging, { recursive: true, force: true });
        }
      }
      return { resolve: { alias: { [stylesheet]: output } } };
    },
  };
}
