import { matchRoutes } from 'react-router-dom';
import { describe, expect, it } from 'vitest';
import { FEATURES, featureNav, featureRoutes, featureSettings, featureTitle } from '.';

const routes = FEATURES.flatMap((f) => f.routes ?? []);

describe('feature registry', () => {
  it('gives every feature and route a unique key', () => {
    expect(new Set(FEATURES.map((f) => f.id)).size).toBe(FEATURES.length);
    expect(new Set(routes.map((r) => r.path)).size).toBe(routes.length);
    expect(new Set(featureSettings.map((s) => s.id)).size).toBe(featureSettings.length);
  });

  it.each([
    ['/background-tasks', 'dashboard'],
    ['/routines', 'dashboard'],
    ['/artifacts', 'dashboard'],
    ['/artifacts/abc', 'dashboard'],
  ])('keeps %s in the %s layout', (url, layout) => {
    const match = matchRoutes(featureRoutes(layout as 'dashboard' | 'page'), url);
    expect(match?.[0].route.path).toBeDefined();
  });

  it('only links nav entries to registered routes', () => {
    for (const item of featureNav) {
      expect(matchRoutes(routes, item.to), item.to).not.toBeNull();
    }
  });

  it.each([
    ['/background-tasks', 'Background tasks'],
    ['/pull-requests', 'Pull requests'],
    ['/routines', 'Routines'],
    ['/artifacts/abc', 'Artifacts'],
    ['/sessions', undefined],
  ])('titles %s as %s', (path, title) => {
    expect(featureTitle(path)).toBe(title);
  });
});
