import { describe, it, expect } from 'vitest';
import { routeComposerSubmit, type ComposerSubmitRoute } from './composerSubmit';

describe('routeComposerSubmit', () => {

  it('aliases /agents to the /agent command (#295)', () => {
    expect(routeComposerSubmit('/agents', { shellExec: true })).toEqual<ComposerSubmitRoute>({
      kind: 'command',
      command: 'agent',
      args: '',
    });
    expect(routeComposerSubmit('/agents plan', { shellExec: true })).toEqual<ComposerSubmitRoute>({
      kind: 'command',
      command: 'agent',
      args: 'plan',
    });
  });

  it('drops empty !-only input (single bang)', () => {
    expect(routeComposerSubmit('!', { shellExec: true })).toEqual<ComposerSubmitRoute>({ kind: 'noop' });
    expect(routeComposerSubmit('!   ', { shellExec: true })).toEqual<ComposerSubmitRoute>({ kind: 'noop' });
  });

});
