import { describe, it, expect, beforeEach } from 'vitest';
import {
  _resetForTests,
  record,
  snapshot,
  summary,
  templatePath,
} from './perfRing';

beforeEach(() => {
  _resetForTests();
});

describe('templatePath', () => {

  it('replaces hex/base64-ish blobs with :id', () => {
    expect(templatePath('/api/session/abc123def456abc123def456/messages')).toBe(
      '/api/session/:id/messages',
    );
  });

});

describe('perfRing storage', () => {

  it('summarises grouped entries with avg/p50/p95/max and errors', () => {
    for (const ms of [10, 20, 30, 40, 50, 60, 70, 80, 90, 100]) {
      record({ pathTemplate: '/api/sessions', method: 'GET', status: 200, durationMs: ms, startedAt: 0 });
    }
    record({ pathTemplate: '/api/sessions', method: 'GET', status: 500, durationMs: 500, startedAt: 0 });
    record({ pathTemplate: '/api/stats', method: 'GET', status: 200, durationMs: 5, startedAt: 0 });

    const rows = summary();
    // Ordered by maxMs desc, so /api/sessions (500ms) is first.
    expect(rows[0].pathTemplate).toBe('/api/sessions');
    expect(rows[0].count).toBe(11);
    expect(rows[0].errorCount).toBe(1);
    expect(rows[0].maxMs).toBe(500);
    // p95 of 11 entries (10..100 + 500) — sorted index floor(0.95*11)=10 → 500.
    expect(rows[0].p95Ms).toBe(500);

    // /api/stats has its own row.
    const stats = rows.find((r) => r.pathTemplate === '/api/stats');
    expect(stats).toBeDefined();
    expect(stats?.count).toBe(1);
    expect(stats?.errorCount).toBe(0);
  });

  it('evicts oldest entries past capacity (ring buffer)', () => {
    // Fill past capacity (100). After 105 records, the first 5 should be gone.
    for (let i = 0; i < 105; i++) {
      record({ pathTemplate: `/api/x${i}`, method: 'GET', status: 200, durationMs: i, startedAt: i });
    }
    const all = snapshot();
    expect(all.length).toBe(100);
    // First entry should be /api/x5 (5..104 retained), last should be /api/x104.
    expect(all[0].pathTemplate).toBe('/api/x5');
    expect(all[all.length - 1].pathTemplate).toBe('/api/x104');
  });
});

