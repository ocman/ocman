// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { PrepareSessionResponse } from './api';
import { getNewSessionCatalog } from './newSessionCatalogCache';

const storageKey = 'ocman.newSessionCatalogs.v1';
const catalog: PrepareSessionResponse = {
  platform: 'opencode', agents: [], commands: [], models: { models: [], hasProviders: false }, liveConnection: false,
};
beforeEach(() => localStorage.removeItem(storageKey));
afterEach(() => vi.restoreAllMocks());

it.each([{}, null, { ...catalog, models: {} }, { ...catalog, agents: {} },
  { ...catalog, commands: null }, { ...catalog, agents: [null] },
  { ...catalog, commands: [{}] }, { ...catalog, models: { models: [{}] } },
])('treats structurally invalid persisted catalogs as cache misses: %j', (invalid) => {
  localStorage.setItem(storageKey, JSON.stringify([['target', invalid]]));
  expect(getNewSessionCatalog('target')).toBeUndefined();
});
