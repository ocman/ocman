import fs from 'node:fs';
import path from 'node:path';

export type VitestProjectKind = 'node-shared' | 'jsdom-shared' | 'isolated';

export interface VitestProjectPartition {
  nodeShared: string[];
  jsdomShared: string[];
  isolated: string[];
}

const TEST_FILE_RE = /\.(?:test|spec)\.[jt]sx?$/;
const JSDOM_PRAGMA_RE = /@vitest-environment\s+jsdom\b/;
// Module mocks, global/env stubs, direct global/window/document/navigator
// mutations, and the session-detail harness (which calls vi.mock internally)
// mutate per-worker state and need per-file isolation.
const NEEDS_ISOLATION_RE =
  /\bvi\.(?:mock|doMock|unmock|doUnmock|resetModules|stubGlobal|stubEnv)\s*\(|from\s+['"]\.\/harness['"]|Object\.defineProperty\s*\(\s*(?:globalThis|global|window|document|navigator)\b|\(\s*(?:globalThis|global|window)\s+as\b|\b(?:globalThis|global|window)(?:\.\w+|\[\s*['"][^'"]+['"]\s*\])\s*=/;

export const DEFAULT_CI_MAX_WORKERS = 4;

/**
 * Cap worker concurrency in CI so Vitest does not saturate shared runners
 * running Go and Playwright jobs alongside it. VITEST_MAX_WORKERS overrides
 * the cap everywhere.
 */
export function vitestMaxWorkers(env: NodeJS.ProcessEnv): number | undefined {
  const override = env.VITEST_MAX_WORKERS?.trim();
  if (override && /^[1-9]\d*$/.test(override)) {
    const parsed = Number(override);
    if (Number.isSafeInteger(parsed)) return parsed;
  }
  return env.CI ? DEFAULT_CI_MAX_WORKERS : undefined;
}

/**
 * Watch mode needs live glob discovery so tests added during a session are
 * picked up without restarting Vitest. Partitioned projects are only used for
 * single-shot (`vitest run` / CI) invocations.
 */
export function isVitestWatchMode(argv: readonly string[], env: NodeJS.ProcessEnv): boolean {
  const args = argv.slice(2);
  if (args.some((arg) => arg === 'run' || arg === '--run' || arg === '--watch=false' || arg === '--no-watch')) {
    return false;
  }
  if (args.some((arg) => arg === 'watch' || arg === '--watch' || arg === '--watch=true')) {
    return true;
  }
  return !env.CI;
}

export function classifyTestFile(source: string): VitestProjectKind {
  if (NEEDS_ISOLATION_RE.test(source)) return 'isolated';
  return JSDOM_PRAGMA_RE.test(source) ? 'jsdom-shared' : 'node-shared';
}

export function partitionTestFiles(
  rootDir: string,
  excludedDirs: ReadonlySet<string>,
): VitestProjectPartition {
  const nodeShared: string[] = [];
  const jsdomShared: string[] = [];
  const isolated: string[] = [];

  const walk = (dir: string) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      if (entry.isDirectory()) {
        if (excludedDirs.has(entry.name)) continue;
        walk(path.join(dir, entry.name));
        continue;
      }
      if (!TEST_FILE_RE.test(entry.name)) continue;
      const fullPath = path.join(dir, entry.name);
      const relPath = path.relative(rootDir, fullPath).split(path.sep).join('/');
      const kind = classifyTestFile(fs.readFileSync(fullPath, 'utf8'));
      if (kind === 'isolated') isolated.push(relPath);
      else if (kind === 'jsdom-shared') jsdomShared.push(relPath);
      else nodeShared.push(relPath);
    }
  };

  walk(rootDir);
  nodeShared.sort();
  jsdomShared.sort();
  isolated.sort();
  return { nodeShared, jsdomShared, isolated };
}
