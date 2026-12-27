// Runs the React Compiler over src and compares the functions it skips with a
// committed baseline. The compiler skips silently, so without this a
// dependency bump or a new unsupported construct drops memoization unnoticed.
//
//   node scripts/check-react-compiler.mjs            compare with the baseline
//   node scripts/check-react-compiler.mjs --update   rewrite the baseline
import { readFile, readdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { transformAsync } from '@babel/core';
import { reactCompilerPreset } from '@vitejs/plugin-react';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const BASELINE = 'react-compiler-baseline.json';

/** Compiles one file with the production preset. */
export async function compileFile(filename, code) {
  let compiled = 0;
  const skipped = new Map();
  const logger = {
    logEvent(_file, event) {
      if (event.kind === 'CompileSuccess') compiled++;
      if (event.kind !== 'CompileError' && event.kind !== 'PipelineError') return;
      // One function can log several errors; the first is the one to fix.
      const line = event.fnLoc?.start.line ?? 0;
      const key = `${line}:${event.fnLoc?.start.column ?? 0}`;
      const detail = event.detail?.options ?? event.detail;
      const reason = detail?.reason ?? String(event.data ?? 'unknown error').split('\n')[0];
      if (!skipped.has(key)) skipped.set(key, { line, reason });
    },
  };
  const { preset, rolldown } = reactCompilerPreset({ logger });
  if (rolldown.filter.code.test(code)) {
    const plugins = /\.tsx$/.test(filename) ? ['typescript', 'jsx'] : ['typescript'];
    await transformAsync(code, {
      filename, babelrc: false, configFile: false, code: false, presets: [preset], parserOpts: { plugins },
    });
  }
  return { compiled, skipped: [...skipped.values()] };
}

/** Lists files that skip more functions than the baseline allows. */
export function regressions(results, baseline) {
  return results.filter(({ file, skipped }) => skipped.length > (baseline[file] ?? 0))
    .map(({ file, skipped }) => [
      `${file}: ${skipped.length} skipped, baseline allows ${baseline[file] ?? 0}`,
      ...skipped.map(({ line, reason }) => `    line ${line}: ${reason}`),
    ].join('\n'));
}

/** Lists baseline entries that allow more skips than remain, so they can be tightened. */
export function staleAllowances(results, baseline) {
  const skipped = new Map(results.map((result) => [result.file, result.skipped.length]));
  return Object.entries(baseline).filter(([file, allowed]) => (skipped.get(file) ?? 0) < allowed)
    .map(([file, allowed]) => `${file}: baseline allows ${allowed}, ${skipped.get(file) ?? 0} skipped`);
}

async function sources() {
  const entries = await readdir(path.join(ROOT, 'src'), { recursive: true });
  return entries.map((entry) => path.posix.join('src', entry.split(path.sep).join('/')))
    .filter((file) => /\.tsx?$/.test(file) && !/\.test\.tsx?$|\.d\.ts$|\/(test|__tests__)\//.test(file))
    .sort();
}

async function main() {
  const results = [];
  for (const file of await sources()) {
    const filename = path.join(ROOT, file);
    results.push({ file, ...await compileFile(filename, await readFile(filename, 'utf8')) });
  }
  const compiled = results.reduce((sum, result) => sum + result.compiled, 0);
  const skipped = results.reduce((sum, result) => sum + result.skipped.length, 0);
  console.log(`React Compiler: ${compiled} functions compiled, ${skipped} skipped`);
  if (process.argv.includes('--update')) {
    const counts = Object.fromEntries(results.filter((result) => result.skipped.length)
      .map((result) => [result.file, result.skipped.length]));
    await writeFile(path.join(ROOT, BASELINE), `${JSON.stringify(counts, null, 2)}\n`);
    return;
  }
  const baseline = JSON.parse(await readFile(path.join(ROOT, BASELINE), 'utf8'));
  const failures = regressions(results, baseline);
  // Nothing compiled and nothing skipped means the compiler did not run.
  if (compiled === 0) failures.push('The React Compiler compiled nothing.');
  if (failures.length) {
    console.error(`${failures.join('\n')}\n\nThe React Compiler now skips code it should memoize. Fix the construct it names, or`
      + ` run "pnpm lint:compiler --update" when the skip is accepted.`);
    process.exitCode = 1;
    return;
  }
  // Not a failure: branches that each remove skips would otherwise break main when both merge.
  // Shown only on success, because an update also accepts new skips.
  const stale = staleAllowances(results, baseline);
  if (stale.length) console.warn(`Run "pnpm lint:compiler --update" to lower the baseline:\n${stale.join('\n')}`);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) await main();
