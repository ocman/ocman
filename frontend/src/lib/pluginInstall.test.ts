import { beforeEach, expect, it, vi } from 'vitest';
import { fetchJSON, postJSON } from './api.requests';
import { pluginInstall } from './pluginInstall';

vi.mock('./api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));
beforeEach(() => vi.clearAllMocks());

it('addresses the selected owner', () => {
  const signal = new AbortController().signal;
  void pluginInstall.preview('box/1', 'a/b');
  void pluginInstall.start('box/1', 'a/b', 'review');
  void pluginInstall.checkUpdates('box/1');
  void pluginInstall.status('box/1', 'a&b', signal);
  void pluginInstall.updates('box/1', signal);
  expect(vi.mocked(postJSON).mock.calls).toEqual([
    ['/api/plugins/install/preview?ownerId=box%2F1', { source: 'a/b' }],
    ['/api/plugins/install?ownerId=box%2F1', { source: 'a/b', review: 'review' }],
    ['/api/plugins/updates?ownerId=box%2F1', {}],
  ]);
  expect(vi.mocked(fetchJSON).mock.calls).toEqual([
    ['/api/plugins/install?ownerId=box%2F1&attempt=a%26b', signal], ['/api/plugins/updates?ownerId=box%2F1', signal],
  ]);
});
