import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import {
  classifyTestFile,
  DEFAULT_CI_MAX_WORKERS,
  isVitestWatchMode,
  partitionTestFiles,
  vitestMaxWorkers,
} from './vitestProjects';

describe('vitestMaxWorkers', () => {
  it('leaves worker count uncapped outside CI', () => {
    expect(vitestMaxWorkers({})).toBeUndefined();
  });

  it('caps workers in CI to avoid saturating shared runners', () => {
    expect(vitestMaxWorkers({ CI: 'true' })).toBe(DEFAULT_CI_MAX_WORKERS);
  });

  it('honors a positive integer VITEST_MAX_WORKERS override', () => {
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '2' })).toBe(2);
    expect(vitestMaxWorkers({ VITEST_MAX_WORKERS: ' 6 ' })).toBe(6);
  });

  it('ignores invalid or unsafe VITEST_MAX_WORKERS values and falls back to the CI default', () => {
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '0' })).toBe(DEFAULT_CI_MAX_WORKERS);
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '99999999999999999999' })).toBe(DEFAULT_CI_MAX_WORKERS);
    expect(vitestMaxWorkers({ VITEST_MAX_WORKERS: 'abc' })).toBeUndefined();
  });
});

describe('isVitestWatchMode', () => {
  it('treats single-shot run commands as non-watch', () => {
    expect(isVitestWatchMode(['node', 'vitest', 'run'], {})).toBe(false);
    expect(isVitestWatchMode(['node', 'vitest', '--run'], {})).toBe(false);
    expect(isVitestWatchMode(['node', 'vitest', '--watch=false'], {})).toBe(false);
    expect(isVitestWatchMode(['node', 'vitest', '--no-watch'], {})).toBe(false);
  });

  it('treats explicit watch commands as watch mode even in CI', () => {
    expect(isVitestWatchMode(['node', 'vitest', 'watch'], { CI: 'true' })).toBe(true);
    expect(isVitestWatchMode(['node', 'vitest', '--watch'], { CI: 'true' })).toBe(true);
    expect(isVitestWatchMode(['node', 'vitest', '--watch=true'], { CI: 'true' })).toBe(true);
  });

  it('defaults to watch locally and non-watch in CI when no flag is passed', () => {
    expect(isVitestWatchMode(['node', 'vitest'], {})).toBe(true);
    expect(isVitestWatchMode(['node', 'vitest'], { CI: 'true' })).toBe(false);
  });
});

describe('classifyTestFile', () => {
  it('routes pure node tests to node-shared', () => {
    expect(classifyTestFile("import { expect, it } from 'vitest';\nit('works', () => expect(1).toBe(1));")).toBe('node-shared');
  });

  it('routes clean jsdom tests to jsdom-shared', () => {
    expect(classifyTestFile("// @vitest-environment jsdom\nimport { render } from '@testing-library/react';")).toBe('jsdom-shared');
  });

  it('routes tests with module mocks, global stubs, direct global mutations, or the session-detail harness to isolated', () => {
    expect(classifyTestFile("vi.mock('./api', () => ({}));")).toBe('isolated');
    expect(classifyTestFile("// @vitest-environment jsdom\nvi.doMock('./api');")).toBe('isolated');
    expect(classifyTestFile("vi.resetModules();")).toBe('isolated');
    expect(classifyTestFile("vi.stubGlobal('fetch', vi.fn());")).toBe('isolated');
    expect(classifyTestFile("vi.stubEnv('CI', '1');")).toBe('isolated');
    expect(classifyTestFile("// @vitest-environment jsdom\nimport { renderSessionPage } from './harness';")).toBe('isolated');
    expect(classifyTestFile("(globalThis as unknown as { window: unknown }).window = {};")).toBe('isolated');
    expect(classifyTestFile("Object.defineProperty(globalThis, 'localStorage', { value: stub });")).toBe('isolated');
    expect(classifyTestFile("globalThis.fetch = vi.fn() as unknown as typeof fetch;")).toBe('isolated');
    expect(classifyTestFile("window.matchMedia = vi.fn();")).toBe('isolated');
    expect(classifyTestFile("Object.defineProperty(document, 'hidden', { value: true });")).toBe('isolated');
    expect(classifyTestFile("Object.defineProperty(navigator, 'clipboard', { value: undefined });")).toBe('isolated');
  });
});

describe('partitionTestFiles', () => {
  const dirs: string[] = [];

  afterEach(() => {
    for (const dir of dirs.splice(0)) fs.rmSync(dir, { recursive: true, force: true });
  });

  it('partitions test files by kind and skips excluded directories', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'vitest-projects-'));
    dirs.push(root);
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.mkdirSync(path.join(root, 'e2e'), { recursive: true });
    fs.writeFileSync(path.join(root, 'src', 'a.test.ts'), 'export {};');
    fs.writeFileSync(path.join(root, 'src', 'b.test.tsx'), '// @vitest-environment jsdom\nexport {};');
    fs.writeFileSync(path.join(root, 'src', 'c.test.ts'), "vi.mock('./x');");
    fs.writeFileSync(path.join(root, 'src', 'helper.ts'), 'export const x = 1;');
    fs.writeFileSync(path.join(root, 'e2e', 'app.spec.ts'), 'export {};');

    expect(partitionTestFiles(root, new Set(['e2e']))).toEqual({
      nodeShared: ['src/a.test.ts'],
      jsdomShared: ['src/b.test.tsx'],
      isolated: ['src/c.test.ts'],
    });
  });
});
