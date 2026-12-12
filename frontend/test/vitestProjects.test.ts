import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { createVitest } from 'vitest/node';
import {
  classifyTestFile,
  DEFAULT_CI_MAX_WORKERS,
  partitionTestFiles,
  shouldPartitionProjects,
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

describe('shouldPartitionProjects', () => {
  it('defaults off for watch mode and ad-hoc local runs', () => {
    expect(shouldPartitionProjects({})).toBe(false);
  });

  it('enables partitioning when VITEST_PARTITION=1 or CI is set', () => {
    expect(shouldPartitionProjects({ VITEST_PARTITION: '1' })).toBe(true);
    expect(shouldPartitionProjects({ CI: 'true' })).toBe(true);
  });

  it('allows opting out in CI with VITEST_PARTITION=0', () => {
    expect(shouldPartitionProjects({ CI: 'true', VITEST_PARTITION: '0' })).toBe(false);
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

describe('live watch discovery', () => {
  it('discovers and runs a test file added after startup when filtered with --testNamePattern run', async () => {
    const frontendDir = path.resolve(import.meta.dirname, '..');
    const tmpDir = fs.mkdtempSync(path.join(frontendDir, 'test', 'watch-discovery-'));
    const relDir = path.relative(frontendDir, tmpDir).split(path.sep).join('/');
    const initialFile = path.join(tmpDir, 'initial.test.ts');
    const addedFile = path.join(tmpDir, 'added.test.ts');
    fs.writeFileSync(
      initialFile,
      "import { expect, it } from 'vitest';\nit('run initial', () => expect(1).toBe(1));\n",
    );

    const prevCI = process.env.CI;
    const prevPartition = process.env.VITEST_PARTITION;
    delete process.env.CI;
    delete process.env.VITEST_PARTITION;

    let vitest: Awaited<ReturnType<typeof createVitest>> | undefined;
    try {
      vitest = await createVitest('test', {
        watch: true,
        testNamePattern: 'run',
        root: frontendDir,
        reporters: [],
      });
      await vitest.start([relDir]);

      fs.writeFileSync(
        addedFile,
        "import { expect, it } from 'vitest';\nit('run added', () => expect(2).toBe(2));\n",
      );

      expect(vitest.projects.some((project) => project.matchesTestGlob(addedFile))).toBe(true);
      const rerun = await vitest.runTestSpecifications(await vitest.globTestSpecifications([relDir]));
      const ranFiles = rerun.testModules.map((mod) => path.basename(mod.moduleId)).sort();
      expect(ranFiles).toEqual(['added.test.ts', 'initial.test.ts']);
      expect(rerun.testModules.every((mod) => mod.ok())).toBe(true);
    } finally {
      await vitest?.close();
      if (prevCI === undefined) delete process.env.CI;
      else process.env.CI = prevCI;
      if (prevPartition === undefined) delete process.env.VITEST_PARTITION;
      else process.env.VITEST_PARTITION = prevPartition;
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  }, 20_000);
});
