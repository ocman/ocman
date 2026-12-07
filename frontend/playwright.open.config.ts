import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './perf',
  testMatch: 'open.spec.ts',
  workers: 1,
  reporter: 'list',
});
